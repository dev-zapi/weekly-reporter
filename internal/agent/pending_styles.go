package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/api/aiseed"
	"github.com/dev-zapi/weekly-reporter/internal/api/prompts"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

var stylesTool = aiclient.Tool{
	Name:        "ai_styles",
	Description: "Read weekly-report AI styles and their writing requirements. Propose style creation, updates, deletion or default changes for browser review.",
	Parameters: json.RawMessage(`{
		"type":"object","required":["operation","params"],"additionalProperties":false,
		"properties":{
			"operation":{"type":"string","enum":["list","get","create","update","delete","set_default"]},
			"reason":{"type":"string","description":"Required for create, update, delete and set_default."},
			"params":{"type":"object","additionalProperties":false,"properties":{
				"id":{"type":"integer","minimum":1,"description":"Style ID for get, update, delete or set_default. Use id or key."},
				"key":{"type":"string","description":"Style key for get, create, update, delete or set_default. With an id for update, key renames the style."},
				"label":{"type":"string"},
				"systemPrompt":{"type":"string","description":"Writing requirements. Required for create."},
				"detailLevel":{"type":"string","enum":["low","medium","high"]},
				"resultOriented":{"type":"string","enum":["low","medium","high"]},
				"isDefault":{"type":"boolean","description":"Optional default filter for list. For create or update, true makes the style default."},
				"offset":{"type":"integer","minimum":0,"description":"List continuation from nextOffset."},
				"limit":{"type":"integer","minimum":1,"maximum":25,"description":"List page size, default 10."}
			}}
		}
	}`),
}

func readStyleTool(ctx context.Context, q *db.Queries, operation string, raw json.RawMessage) (any, error) {
	if operation == "list" {
		return readStyleList(ctx, q, raw)
	}
	args, err := parseMaterialArgs(raw, "id", "key")
	if err != nil {
		return nil, readInputError(err.Error())
	}
	if err := aiseed.EnsureStyles(ctx, q); err != nil {
		return nil, err
	}
	row, err := resolveStyle(ctx, q, args, false)
	if errors.Is(err, errPendingTarget) {
		return nil, readInputError(err.Error())
	}
	if err != nil {
		return nil, err
	}
	return styleResult(row), nil
}

func readStyleList(ctx context.Context, q *db.Queries, raw json.RawMessage) (any, error) {
	params := struct {
		IsDefault *bool `json:"isDefault"`
		Offset    int   `json:"offset"`
		Limit     int   `json:"limit"`
	}{Limit: 10}
	if err := decodeObject(string(raw), &params); err != nil || params.Offset < 0 || params.Limit < 1 || params.Limit > 25 {
		return nil, readInputError("ai_styles.list expects an optional isDefault filter, limit between 1 and 25, and a nonnegative offset")
	}
	if err := aiseed.EnsureStyles(ctx, q); err != nil {
		return nil, err
	}
	rows, err := prompts.ListStyles(ctx, q)
	if err != nil {
		return nil, err
	}
	type styleSummary struct {
		ID        int64  `json:"id"`
		Key       string `json:"key"`
		Label     string `json:"label"`
		IsDefault bool   `json:"isDefault"`
	}
	styles := make([]styleSummary, 0, len(rows))
	for _, row := range rows {
		isDefault := row.IsDefault != 0
		if params.IsDefault == nil || *params.IsDefault == isDefault {
			styles = append(styles, styleSummary{row.ID, row.Key, row.Label, isDefault})
		}
	}
	var next *int
	if params.Offset < len(styles)-params.Limit {
		next = ptr(params.Offset + params.Limit)
	}
	return struct {
		Styles     []styleSummary `json:"styles"`
		NextOffset *int           `json:"nextOffset,omitempty"`
	}{Styles: readPage(styles, params.Offset, params.Limit), NextOffset: next}, nil
}

func resolveStyle(ctx context.Context, q *db.Queries, args materialArgs, allowRename bool) (db.AiStyle, error) {
	if value, ok := args["id"]; ok {
		var id int64
		if json.Unmarshal(value, &id) != nil || id < 1 {
			return db.AiStyle{}, fmt.Errorf("style id must be a positive integer: %w", errPendingTarget)
		}
		if _, ok := args["key"]; ok && !allowRename {
			return db.AiStyle{}, fmt.Errorf("specify either style id or key: %w", errPendingTarget)
		}
		delete(args, "id")
		return prompts.GetStyleByID(ctx, q, id)
	}
	var key string
	if json.Unmarshal(args["key"], &key) != nil || key == "" {
		return db.AiStyle{}, fmt.Errorf("a style id or key is required: %w", errPendingTarget)
	}
	delete(args, "key")
	return prompts.GetStyleByKey(ctx, q, key)
}

func prepareStyleChange(ctx context.Context, tx *db.Queries, operation string, raw json.RawMessage) (materialMutation, error) {
	fields := []string{"key", "label", "systemPrompt", "detailLevel", "resultOriented", "isDefault"}
	switch operation {
	case "delete", "set_default":
		fields = []string{"id", "key"}
	case "update":
		fields = append(fields, "id")
	}
	args, err := parseMaterialArgs(raw, fields...)
	if err != nil {
		return materialMutation{}, err
	}
	if err := aiseed.EnsureStyles(ctx, tx); err != nil {
		return materialMutation{}, err
	}
	var before *db.AiStyle
	if operation != "create" {
		current, err := resolveStyle(ctx, tx, args, operation == "update")
		if err != nil {
			return materialMutation{}, err
		}
		before = &current
	}
	if operation == "delete" {
		return prepareStyleRemoval(ctx, tx, *before)
	}

	body, err := args.body()
	if err != nil {
		return materialMutation{}, err
	}
	var change prompts.StyleWrite
	switch operation {
	case "create":
		input, ok := prompts.ParseStyleCreate(body)
		if !ok {
			return materialMutation{}, fmt.Errorf("invalid style fields: %w", errPendingTarget)
		}
		change, err = prompts.PrepareStyleCreate(ctx, tx, input)
	case "update":
		input, ok := prompts.ParseStyleUpdate(body)
		if !ok || len(body) == 0 {
			return materialMutation{}, fmt.Errorf("provide valid style fields to update: %w", errPendingTarget)
		}
		change, err = prompts.PrepareStyleUpdate(ctx, tx, *before, input)
	case "set_default":
		change, err = prompts.PrepareStyleDefault(ctx, tx, *before)
	}
	if errors.Is(err, prompts.ErrStyleKeyTaken) || errors.Is(err, prompts.ErrStyleDefaultRequired) {
		return materialMutation{}, fmt.Errorf("%s: %w", err, errPendingTarget)
	}
	if err != nil {
		return materialMutation{}, err
	}

	diff := styleDiff(before, &change.After)
	for _, oldDefault := range change.PreviousDefaults {
		if oldDefault.ID != change.After.ID {
			diff = append(diff, ChangeDiff{Target: styleLabel(oldDefault), Field: "Default", Before: true, After: false})
		}
	}
	target := "New AI style: " + change.After.Key
	if before != nil {
		target = styleLabel(*before)
	}
	return materialMutation{
		preview: pendingPreview{Target: target, Before: struct {
			Style    *db.AiStyle
			Defaults []db.AiStyle
		}{before, change.PreviousDefaults}, Diff: diff},
		apply: func(now time.Time) (any, error) {
			row, err := change.Apply(ctx, tx, now)
			return styleResult(row), err
		},
	}, nil
}

func prepareStyleRemoval(ctx context.Context, tx *db.Queries, style db.AiStyle) (materialMutation, error) {
	change, err := prompts.PrepareStyleDelete(ctx, tx, style)
	if errors.Is(err, prompts.ErrLastStyle) || errors.Is(err, prompts.ErrDeleteDefaultStyle) {
		return materialMutation{}, fmt.Errorf("%s: %w", err, errPendingTarget)
	}
	if err != nil {
		return materialMutation{}, err
	}
	diff := styleDiff(&style, nil)
	for _, template := range change.Templates {
		diff = append(diff, ChangeDiff{
			Target: fmt.Sprintf("Template #%d: %s", template.ID, template.Name),
			Field:  "AI style", Before: style.Key, After: "formal",
		})
	}
	for _, report := range change.Reports {
		diff = append(diff, ChangeDiff{
			Target: fmt.Sprintf("Report #%d: %s", report.ID, report.Title),
			Field:  "AI style override", Before: style.Key,
		})
	}
	return materialMutation{
		preview: pendingPreview{Target: styleLabel(style), Before: change, Diff: diff},
		apply: func(now time.Time) (any, error) {
			return deletedMaterial(style.ID), change.Apply(ctx, tx, now)
		},
	}, nil
}

func styleResult(row db.AiStyle) any {
	return struct {
		Style prompts.StyleJSON `json:"style"`
	}{Style: prompts.StyleView(row)}
}

func styleLabel(row db.AiStyle) string { return fmt.Sprintf("AI style #%d: %s", row.ID, row.Key) }

func styleDiff(before, after *db.AiStyle) []ChangeDiff {
	values := func(row *db.AiStyle) []any {
		if row == nil {
			return make([]any, 6)
		}
		return []any{row.Key, row.Label, row.SystemPrompt, materialString(row.DetailLevel), materialString(row.ResultOriented), row.IsDefault != 0}
	}
	return materialDiff([]string{"Key", "Label", "Writing requirements", "Detail level", "Result orientation", "Default"}, values(before), values(after))
}

package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/api/templates"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/officialtemplates"
)

var templatesTool = aiclient.Tool{
	Name:        "templates",
	Description: "Read official and user weekly-report templates. Propose template creation, cloning, updates or deletion for browser review. Official templates can only be read or cloned.",
	Parameters: json.RawMessage(`{
		"type":"object","required":["operation","params"],"additionalProperties":false,
		"properties":{
			"operation":{"type":"string","enum":["list","get","create","clone","update","delete"]},
			"reason":{"type":"string","description":"Required for create, clone, update and delete."},
			"params":{"type":"object","additionalProperties":false,"properties":{
				"id":{"type":["integer","string"],"description":"Template ID for get, update and delete. User IDs are positive numbers. Official IDs start with official-."},
				"origin":{"type":"string","enum":["official","user"],"description":"Optional list filter."},
				"offset":{"type":"integer","minimum":0,"description":"List continuation from nextOffset."},
				"limit":{"type":"integer","minimum":1,"maximum":25,"description":"List page size, default 10."},
				"sourceId":{"type":"string","description":"Required for clone. Pass an official ID or user- followed by the numeric ID."},
				"name":{"type":"string","description":"Required for create and full update. Optional override for clone."},
				"content":{"type":"string","description":"Markdown required for create and full update. Optional override for clone."},
				"description":{"type":"string"},"tags":{"type":"string"},
				"aiStyle":{"type":"string","description":"Style key for create or update. An update with only aiStyle preserves the other fields."}
			}}
		}
	}`),
}

type materialMutation struct {
	preview pendingPreview
	apply   func(time.Time) (any, error)
}

func materialOperation(operation string, prepare func(context.Context, *db.Queries, string, json.RawMessage) (materialMutation, error)) pendingOperation {
	return pendingOperation{
		preview: func(ctx context.Context, tx *db.Queries, raw json.RawMessage) (pendingPreview, error) {
			change, err := prepare(ctx, tx, operation, raw)
			return change.preview, err
		},
		apply: func(ctx context.Context, tx *db.Queries, raw json.RawMessage, now time.Time) (any, error) {
			change, err := prepare(ctx, tx, operation, raw)
			if err != nil {
				return nil, err
			}
			return change.apply(now)
		},
	}
}

type materialArgs map[string]json.RawMessage

func parseMaterialArgs(raw json.RawMessage, fields ...string) (materialArgs, error) {
	var args materialArgs
	if err := json.Unmarshal(raw, &args); err != nil || args == nil {
		return nil, fmt.Errorf("params must be an object: %w", errPendingTarget)
	}
	for field := range args {
		allowed := false
		for _, key := range fields {
			if key == field {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, fmt.Errorf("unexpected parameter %q: %w", field, errPendingTarget)
		}
	}
	return args, nil
}

func (args materialArgs) body() (map[string]any, error) {
	body := make(map[string]any, len(args))
	for key, raw := range args {
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, fmt.Errorf("invalid %s: %w", key, errPendingTarget)
		}
		body[key] = value
	}
	return body, nil
}

func (args materialArgs) templateID() (string, error) {
	var id string
	if json.Unmarshal(args["id"], &id) == nil {
		if strings.HasPrefix(id, "official-") {
			return id, nil
		}
		id = strings.TrimPrefix(id, "user-")
		if number, err := strconv.ParseInt(id, 10, 64); err == nil && number > 0 {
			return strconv.FormatInt(number, 10), nil
		}
	} else {
		var number int64
		if json.Unmarshal(args["id"], &number) == nil && number > 0 {
			return strconv.FormatInt(number, 10), nil
		}
	}
	return "", fmt.Errorf("id must identify an official or user template: %w", errPendingTarget)
}

func readTemplateTool(ctx context.Context, q *db.Queries, operation string, raw json.RawMessage) (any, error) {
	if operation == "list" {
		return readTemplateList(ctx, q, raw)
	}

	args, err := parseMaterialArgs(raw, "id")
	if err != nil {
		return nil, readInputError(err.Error())
	}
	id, err := args.templateID()
	if err != nil {
		return nil, readInputError(err.Error())
	}
	if strings.HasPrefix(id, "official-") {
		row, ok := officialtemplates.ByID(id)
		if !ok {
			return nil, sql.ErrNoRows
		}
		return templateResult(row), nil
	}
	row, err := templates.GetUser(ctx, q, id)
	if err != nil {
		return nil, err
	}
	return templateResult(templates.TemplateView(row)), nil
}

func readTemplateList(ctx context.Context, q *db.Queries, raw json.RawMessage) (any, error) {
	params := struct {
		Origin string `json:"origin"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}{Limit: 10}
	if err := decodeObject(string(raw), &params); err != nil || params.Offset < 0 || params.Limit < 1 || params.Limit > 25 {
		return nil, readInputError("templates.list expects an optional origin filter, limit between 1 and 25, and a nonnegative offset")
	}
	if params.Origin != "" && params.Origin != "official" && params.Origin != "user" {
		return nil, readInputError("origin must be official or user")
	}
	list, err := templates.List(ctx, q, params.Origin)
	if err != nil {
		return nil, err
	}
	type summary struct {
		ID      any    `json:"id"`
		Name    string `json:"name"`
		AIStyle string `json:"aiStyle"`
	}
	official, user := []summary{}, []summary{}
	for _, row := range list.Official {
		official = append(official, summary{row.ID, row.Name, row.AiStyle})
	}
	for _, row := range list.User {
		user = append(user, summary{row.ID, row.Name, row.AiStyle})
	}
	items := readPage(append(official, user...), params.Offset, params.Limit)
	officialOnPage := min(max(len(official)-params.Offset, 0), len(items))
	var next *int
	if params.Offset < len(official)+len(user)-params.Limit {
		next = ptr(params.Offset + params.Limit)
	}
	return struct {
		Official   []summary `json:"official"`
		User       []summary `json:"user"`
		NextOffset *int      `json:"nextOffset,omitempty"`
	}{Official: items[:officialOnPage], User: items[officialOnPage:], NextOffset: next}, nil
}

func templateResult(template any) any {
	return struct {
		Template any `json:"template"`
	}{Template: template}
}

func prepareTemplateChange(ctx context.Context, tx *db.Queries, operation string, raw json.RawMessage) (materialMutation, error) {
	fields := []string{"name", "content", "description", "tags", "aiStyle"}
	switch operation {
	case "clone":
		fields = []string{"sourceId", "name", "content"}
	case "delete":
		fields = []string{"id"}
	case "update":
		fields = append(fields, "id")
	}
	args, err := parseMaterialArgs(raw, fields...)
	if err != nil {
		return materialMutation{}, err
	}

	var before *db.Template
	var snapshot any
	if operation == "update" || operation == "delete" {
		id, err := args.templateID()
		if err != nil {
			return materialMutation{}, err
		}
		if strings.HasPrefix(id, "official-") {
			return materialMutation{}, fmt.Errorf("official templates cannot be updated or deleted: %w", errPendingTarget)
		}
		current, err := templates.GetUser(ctx, tx, id)
		if err != nil {
			return materialMutation{}, err
		}
		before = &current
		snapshot = current
		delete(args, "id")
	}

	body, err := args.body()
	if err != nil {
		return materialMutation{}, err
	}
	var after *db.Template
	var draft db.Template
	switch operation {
	case "create":
		draft, err = templates.PrepareCreate(body)
	case "clone":
		draft, snapshot, err = templates.PrepareClone(ctx, tx, body)
	case "update":
		if len(body) == 0 {
			return materialMutation{}, fmt.Errorf("provide template fields to update: %w", errPendingTarget)
		}
		draft, err = templates.PrepareUpdate(*before, body)
	}
	if errors.Is(err, templates.ErrValidation) {
		return materialMutation{}, fmt.Errorf("%s: %w", err, errPendingTarget)
	}
	if err != nil {
		return materialMutation{}, err
	}

	target := "New template: " + draft.Name
	if operation != "delete" {
		after = &draft
	}
	if before != nil {
		target = fmt.Sprintf("Template #%d: %s", before.ID, before.Name)
	}

	return materialMutation{
		preview: pendingPreview{Target: target, Before: snapshot, Diff: templateDiff(before, after)},
		apply: func(now time.Time) (any, error) {
			if operation == "delete" {
				return deletedMaterial(before.ID), templates.Delete(ctx, tx, before.ID)
			}
			var row db.Template
			var err error
			if operation == "update" {
				row, err = templates.Update(ctx, tx, draft, now)
			} else {
				row, err = templates.Insert(ctx, tx, draft, now)
			}
			return templateResult(templates.TemplateView(row)), err
		},
	}, nil
}

func templateDiff(before, after *db.Template) []ChangeDiff {
	values := func(row *db.Template) []any {
		if row == nil {
			return make([]any, 6)
		}
		return []any{row.Name, row.Content, materialString(row.Description), materialString(row.Tags), row.AiStyle, materialString(row.SourceTemplateID)}
	}
	return materialDiff([]string{"Name", "Content", "Description", "Tags", "AI style", "Clone source"}, values(before), values(after))
}

func materialDiff(fields []string, before, after []any) []ChangeDiff {
	result := make([]ChangeDiff, 0, len(fields))
	for i, field := range fields {
		if !reflect.DeepEqual(before[i], after[i]) {
			result = append(result, ChangeDiff{Field: field, Before: before[i], After: after[i]})
		}
	}
	return result
}

func materialString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func deletedMaterial(id int64) any {
	return struct {
		ID      int64 `json:"id"`
		Deleted bool  `json:"deleted"`
	}{ID: id, Deleted: true}
}

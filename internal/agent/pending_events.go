package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/api/events"
	"github.com/dev-zapi/weekly-reporter/internal/api/tags"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

var errPendingTarget = errors.New("change target is unavailable")

var pendingOperations = map[string]pendingOperation{
	"reports.create":            {preview: previewReportCreate, apply: applyReportCreate},
	"reports.update":            {preview: previewReportUpdate, apply: applyReportUpdate},
	"reports.delete":            {preview: previewReportDelete, apply: applyReportDelete},
	"reports.regenerate_source": {preview: previewSourceRegeneration, apply: applySourceRegeneration},
	syncOperation:               {preview: previewSync},
	"events.create":             {preview: previewEventCreate, apply: applyEventCreate},
	"events.update":             {preview: previewEventUpdate, apply: applyEventUpdate},
	"events.delete":             {preview: previewEventDelete, apply: applyEventDelete},
	planCreateOperation:         planPending(previewPlanCreate, applyPlanCreate),
	"plans.update":              planPending(previewPlanUpdate, applyPlanUpdate),
	"plans.delete":              planPending(previewPlanDelete, applyPlanDelete),
	"plans.defer":               planPending(previewPlanDefer, applyPlanDefer),
	planCommentAddOperation:     planPending(previewPlanCommentAdd, applyPlanCommentAdd),
	"plan_comments.delete":      planPending(previewPlanCommentDelete, applyPlanCommentDelete),
	"templates.create":          materialOperation("create", prepareTemplateChange),
	"templates.clone":           materialOperation("clone", prepareTemplateChange),
	"templates.update":          materialOperation("update", prepareTemplateChange),
	"templates.delete":          materialOperation("delete", prepareTemplateChange),
	"ai_styles.create":          materialOperation("create", prepareStyleChange),
	"ai_styles.update":          materialOperation("update", prepareStyleChange),
	"ai_styles.delete":          materialOperation("delete", prepareStyleChange),
	"ai_styles.set_default":     materialOperation("set_default", prepareStyleChange),
	"tags.rename":               {preview: previewTagRename, apply: applyTagRename},
	"tags.delete":               {preview: previewTagDelete, apply: applyTagDelete},
	annotationReplyOperation: planPending(previewAnnotationReply, func(ctx context.Context, tx *db.Queries, params annotationReplyParams, now int64) (any, error) {
		return applyAnnotationReply(ctx, tx, params, now)
	}),
}

type eventCreateParams struct {
	Content   string `json:"content"`
	EventTime int64  `json:"eventTime"`
}

type eventUpdateParams struct {
	ID          int64   `json:"id"`
	Content     *string `json:"content,omitempty"`
	EventTime   *int64  `json:"eventTime,omitempty"`
	IsImportant *bool   `json:"isImportant,omitempty"`
}

type eventIDParams struct {
	ID int64 `json:"id"`
}

type tagRenameParams struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type tagDeleteParams struct {
	Name string `json:"name"`
}

func eventLabel(id int64) string { return fmt.Sprintf("Event #%d", id) }

func previewEventCreate(_ context.Context, _ *db.Queries, raw json.RawMessage) (pendingPreview, error) {
	var params eventCreateParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return pendingPreview{}, err
	}
	return pendingPreview{
		Target: "New manual event",
		Diff: []ChangeDiff{
			{Field: "Content", After: params.Content},
			{Field: "Event time", After: time.Unix(params.EventTime, 0).UTC().Format(time.RFC3339)},
		},
	}, nil
}

func applyEventCreate(ctx context.Context, tx *db.Queries, raw json.RawMessage, now time.Time) (any, error) {
	var params eventCreateParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, err
	}
	return events.CreateManualEvent(ctx, tx, params.Content, time.Unix(params.EventTime, 0), now)
}

type eventChangeBefore struct {
	Event events.EventDetail
	Links []db.ListEventChangeLinksRow
}

func readEventChangeBefore(ctx context.Context, tx *db.Queries, id int64) (eventChangeBefore, error) {
	event, err := events.Get(ctx, tx, id)
	if err != nil {
		return eventChangeBefore{}, err
	}
	slices.Sort(event.Tags)
	links, err := tx.ListEventChangeLinks(ctx, id)
	return eventChangeBefore{Event: event, Links: links}, err
}

func previewEventUpdate(ctx context.Context, tx *db.Queries, raw json.RawMessage) (pendingPreview, error) {
	var params eventUpdateParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return pendingPreview{}, err
	}
	before, err := readEventChangeBefore(ctx, tx, params.ID)
	if err != nil {
		return pendingPreview{}, err
	}
	if before.Event.Source != "manual" && (params.Content != nil || params.EventTime != nil) {
		return pendingPreview{}, fmt.Errorf("only manual events support editing content or time: %w", errPendingTarget)
	}
	preview := pendingPreview{Target: eventLabel(params.ID), Before: before, Diff: []ChangeDiff{}}
	if params.Content != nil {
		preview.Diff = append(preview.Diff, ChangeDiff{Field: "Content", Before: before.Event.Content, After: *params.Content})
	}
	if params.EventTime != nil {
		preview.Diff = append(preview.Diff, ChangeDiff{
			Field: "Event time", Before: before.Event.EventTime, After: time.Unix(*params.EventTime, 0).UTC().Format("2006-01-02T15:04:05.000Z"),
		})
	}
	if params.IsImportant != nil {
		preview.Diff = append(preview.Diff, ChangeDiff{Field: "Important", Before: before.Event.IsImportant, After: *params.IsImportant})
	}
	return preview, nil
}

func applyEventUpdate(ctx context.Context, tx *db.Queries, raw json.RawMessage, now time.Time) (any, error) {
	var params eventUpdateParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, err
	}
	update := db.UpdateRawEventParams{ID: params.ID, Content: params.Content, EventTime: params.EventTime, UpdatedAt: now.Unix()}
	if params.IsImportant != nil {
		flag := int64(0)
		if *params.IsImportant {
			flag = 1
		}
		update.IsImportant = &flag
	}
	return events.Update(ctx, tx, update)
}

func previewEventDelete(ctx context.Context, tx *db.Queries, raw json.RawMessage) (pendingPreview, error) {
	var params eventIDParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return pendingPreview{}, err
	}
	before, err := readEventChangeBefore(ctx, tx, params.ID)
	if err != nil {
		return pendingPreview{}, err
	}
	if before.Event.Source != "manual" {
		return pendingPreview{}, fmt.Errorf("%s: %w", events.ErrNotManual, errPendingTarget)
	}
	preview := pendingPreview{Target: eventLabel(params.ID), Before: before, Diff: []ChangeDiff{
		{Field: "Content", Before: before.Event.Content},
		{Field: "Event time", Before: before.Event.EventTime},
	}}
	for start := 0; start < len(before.Links); {
		end := start + 1
		kind := before.Links[start].Kind
		for end < len(before.Links) && before.Links[end].Kind == kind {
			end++
		}
		preview.Diff = append(preview.Diff, ChangeDiff{Field: kind, Before: end - start, After: 0})
		start = end
	}
	return preview, nil
}

func applyEventDelete(ctx context.Context, tx *db.Queries, raw json.RawMessage, _ time.Time) (any, error) {
	var params eventIDParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, err
	}
	if err := events.DeleteManualEvent(ctx, tx, params.ID, false); err != nil {
		return nil, err
	}
	return struct {
		ID      int64 `json:"id"`
		Deleted bool  `json:"deleted"`
	}{ID: params.ID, Deleted: true}, nil
}

func previewTagRename(ctx context.Context, tx *db.Queries, raw json.RawMessage) (pendingPreview, error) {
	var params tagRenameParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return pendingPreview{}, err
	}
	return previewTagChange(ctx, tx, params.From, params.To)
}

func previewTagDelete(ctx context.Context, tx *db.Queries, raw json.RawMessage) (pendingPreview, error) {
	var params tagDeleteParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return pendingPreview{}, err
	}
	return previewTagChange(ctx, tx, params.Name, "")
}

func previewTagChange(ctx context.Context, tx *db.Queries, from, to string) (pendingPreview, error) {
	rows, err := tx.ListEventsByTagName(ctx, from)
	if err != nil {
		return pendingPreview{}, err
	}
	if len(rows) == 0 {
		return pendingPreview{}, fmt.Errorf("tag #%s has no events: %w", from, errPendingTarget)
	}
	slices.SortFunc(rows, func(a, b db.ListEventsByTagNameRow) int { return cmp.Compare(a.ID, b.ID) })
	preview := pendingPreview{Target: "#" + from, Diff: []ChangeDiff{}}
	var overlapIDs []int64
	if to != "" {
		preview.Target += " → #" + to
		targetIDs, err := tx.ListEventIDsByTagName(ctx, to)
		if err != nil {
			return pendingPreview{}, err
		}
		slices.Sort(targetIDs)
		for _, event := range rows {
			if _, includes := slices.BinarySearch(targetIDs, event.ID); includes {
				overlapIDs = append(overlapIDs, event.ID)
			}
		}
	}
	preview.Before = struct {
		Events     []db.ListEventsByTagNameRow
		OverlapIDs []int64
	}{rows, overlapIDs}

	for _, event := range rows {
		content := tags.RemoveTagFromContent(event.Content, from)
		field := "Tag"
		var afterTag any
		if to != "" {
			content = tags.RenameTagInContent(event.Content, from, to)
			afterTag = "#" + to
			if _, overlaps := slices.BinarySearch(overlapIDs, event.ID); overlaps {
				field = "Tag (merge)"
			}
		}
		preview.Diff = append(preview.Diff, ChangeDiff{
			Target: eventLabel(event.ID), Field: field, Before: "#" + from, After: afterTag,
		})
		if content != event.Content {
			preview.Diff = append(preview.Diff, ChangeDiff{
				Target: eventLabel(event.ID), Field: "Content", Before: event.Content, After: content,
			})
		}
	}
	return preview, nil
}

func applyTagRename(ctx context.Context, tx *db.Queries, raw json.RawMessage, _ time.Time) (any, error) {
	var params tagRenameParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, err
	}
	return tags.Rename(ctx, tx, params.From, params.To)
}

func applyTagDelete(ctx context.Context, tx *db.Queries, raw json.RawMessage, _ time.Time) (any, error) {
	var params tagDeleteParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, err
	}
	removed, err := tags.Remove(ctx, tx, params.Name)
	return struct {
		Removed int64 `json:"removed"`
	}{Removed: removed}, err
}

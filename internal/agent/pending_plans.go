package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/api/plans"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

func init() {
	pendingOperations[planCreateOperation] = planPending(previewPlanCreate, applyPlanCreate)
	pendingOperations["plans.update"] = planPending(previewPlanUpdate, applyPlanUpdate)
	pendingOperations["plans.delete"] = planPending(previewPlanDelete, applyPlanDelete)
	pendingOperations["plans.defer"] = planPending(previewPlanDefer, applyPlanDefer)
	pendingOperations[planCommentAddOperation] = planPending(previewPlanCommentAdd, applyPlanCommentAdd)
	pendingOperations["plan_comments.delete"] = planPending(previewPlanCommentDelete, applyPlanCommentDelete)
}

func planPending[T any](
	preview func(context.Context, *db.Queries, T) (pendingPreview, error),
	apply func(context.Context, *db.Queries, T, int64) (any, error),
) pendingOperation {
	decode := func(raw json.RawMessage) (T, error) {
		var params T
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		err := decoder.Decode(&params)
		return params, err
	}
	return pendingOperation{
		preview: func(ctx context.Context, tx *db.Queries, raw json.RawMessage) (pendingPreview, error) {
			params, err := decode(raw)
			if err != nil {
				return pendingPreview{}, err
			}
			value, err := preview(ctx, tx, params)
			if isPlanInputError(err) {
				err = fmt.Errorf("%s: %w", err, errPendingTarget)
			}
			return value, err
		},
		apply: func(ctx context.Context, tx *db.Queries, raw json.RawMessage, now time.Time) (any, error) {
			params, err := decode(raw)
			if err != nil {
				return nil, err
			}
			return apply(ctx, tx, params, now.Unix())
		},
	}
}

func isPlanInputError(err error) bool {
	var input plans.InputError
	return errors.As(err, &input)
}

type planIDParams struct {
	ID int64 `json:"id"`
}

type planUpdateParams struct {
	ID     int64          `json:"id"`
	Fields map[string]any `json:"fields"`
}

type planCommentAddParams struct {
	ID      int64  `json:"id"`
	Content string `json:"content"`
	Author  string `json:"author"`
}

type planCommentDeleteParams struct {
	ID        int64 `json:"id"`
	CommentID int64 `json:"commentId"`
}

func itemLabel(id int64) string { return fmt.Sprintf("Plan item #%d", id) }

func periodLabel(period plans.Period) string {
	return fmt.Sprintf("%s %s to %s", period.Scope, period.PeriodStart, period.PeriodEnd)
}

func previewPlanCreate(ctx context.Context, tx *db.Queries, params map[string]any) (pendingPreview, error) {
	draft, err := plans.PrepareCreateItem(ctx, tx, params)
	if err != nil {
		return pendingPreview{}, err
	}
	preview := pendingPreview{
		Target: "New plan item",
		Before: draft.Period,
		Diff: []ChangeDiff{
			{Field: "Period", After: periodLabel(draft.Period)},
			{Field: "Text", After: draft.Values.Text},
			{Field: "Priority", After: draft.Values.Priority},
			{Field: "Important", After: draft.Values.IsImportant != 0},
			{Field: "Urgent", After: draft.Values.IsUrgent != 0},
			{Field: "Project scope", After: draft.Values.ProjectScope},
		},
	}
	if draft.Values.ParentItemID != nil {
		preview.Diff = append(preview.Diff, ChangeDiff{Field: "Parent item", After: *draft.Values.ParentItemID})
	}
	return preview, nil
}

func applyPlanCreate(ctx context.Context, tx *db.Queries, params map[string]any, now int64) (any, error) {
	return plans.CreateItem(ctx, tx, params, now)
}

func previewPlanUpdate(ctx context.Context, tx *db.Queries, params planUpdateParams) (pendingPreview, error) {
	draft, err := plans.PrepareUpdateItem(ctx, tx, params.ID, params.Fields)
	if err != nil {
		return pendingPreview{}, err
	}
	before, p := draft.Before, draft.Values
	preview := pendingPreview{Target: itemLabel(params.ID), Before: before, Diff: []ChangeDiff{}}
	addPlanField(&preview, "Text", before.Text, p.Text)
	addPlanField(&preview, "Status", before.Status, p.Status)
	addPlanField(&preview, "Priority", before.Priority, p.Priority)
	if p.IsImportant != nil {
		preview.Diff = append(preview.Diff, ChangeDiff{Field: "Important", Before: before.IsImportant, After: *p.IsImportant != 0})
	}
	if p.IsUrgent != nil {
		preview.Diff = append(preview.Diff, ChangeDiff{Field: "Urgent", Before: before.IsUrgent, After: *p.IsUrgent != 0})
	}
	addPlanField(&preview, "Project scope", before.ProjectScope, p.ProjectScope)
	addPlanField(&preview, "Position", before.Position, p.Position)
	if draft.SetParent {
		preview.Diff = append(preview.Diff, ChangeDiff{Field: "Parent item", Before: before.ParentItemID, After: p.ParentItemID})
	}
	return preview, nil
}

func addPlanField[T any](preview *pendingPreview, field string, before T, after *T) {
	if after != nil {
		preview.Diff = append(preview.Diff, ChangeDiff{Field: field, Before: before, After: *after})
	}
}

func applyPlanUpdate(ctx context.Context, tx *db.Queries, params planUpdateParams, now int64) (any, error) {
	return plans.UpdateItem(ctx, tx, params.ID, params.Fields, now)
}

func previewPlanDelete(ctx context.Context, tx *db.Queries, params planIDParams) (pendingPreview, error) {
	state, err := plans.ReadItemChangeState(ctx, tx, params.ID)
	if err != nil {
		return pendingPreview{}, err
	}
	preview := pendingPreview{Target: itemLabel(params.ID), Before: state, Diff: []ChangeDiff{
		{Field: "Text", Before: state.Item.Text},
		{Field: "Status", Before: state.Item.Status},
	}}
	for _, link := range state.Links {
		switch link.Kind {
		case "Child item", "Fulfillment event":
			preview.Diff = append(preview.Diff, ChangeDiff{Field: link.Kind + " link", Before: link.ResourceID})
		case "Comment":
			preview.Diff = append(preview.Diff, ChangeDiff{Field: link.Kind, Before: link.ResourceID})
		}
	}
	return preview, nil
}

type planDeleteResult struct {
	ID      int64 `json:"id"`
	Deleted bool  `json:"deleted"`
}

func applyPlanDelete(ctx context.Context, tx *db.Queries, params planIDParams, now int64) (any, error) {
	err := plans.DeleteItem(ctx, tx, params.ID, now, false)
	return planDeleteResult{ID: params.ID, Deleted: err == nil}, err
}

func previewPlanDefer(ctx context.Context, tx *db.Queries, params planIDParams) (pendingPreview, error) {
	draft, err := plans.PrepareDeferItem(ctx, tx, params.ID)
	if err != nil {
		return pendingPreview{}, err
	}
	preview := pendingPreview{
		Target: itemLabel(params.ID), Before: draft,
		Diff: []ChangeDiff{
			{Field: "Text", Before: draft.Before.Text, After: draft.Before.Text},
			{Field: "Status of original item", Before: draft.Before.Status, After: "deferred"},
			{Field: "New item period", After: periodLabel(draft.Next.Period)},
		},
	}
	if draft.Before.ParentItemID != nil {
		preview.Diff = append(preview.Diff, ChangeDiff{
			Field: "Parent item", Before: draft.Before.ParentItemID, After: draft.Next.Values.ParentItemID,
		})
	}
	return preview, nil
}

func applyPlanDefer(ctx context.Context, tx *db.Queries, params planIDParams, now int64) (any, error) {
	return plans.DeferItem(ctx, tx, params.ID, now)
}

func previewPlanCommentAdd(ctx context.Context, tx *db.Queries, params planCommentAddParams) (pendingPreview, error) {
	row, err := tx.GetPlanItem(ctx, params.ID)
	if err != nil {
		return pendingPreview{}, err
	}
	return pendingPreview{
		Target: itemLabel(params.ID),
		Before: row,
		Diff: []ChangeDiff{
			{Field: "Plan item", Before: row.Text},
			{Field: "New comment", After: params.Content},
		},
	}, nil
}

func applyPlanCommentAdd(ctx context.Context, tx *db.Queries, params planCommentAddParams, now int64) (any, error) {
	return plans.AddComment(ctx, tx, params.ID, params.Content, &params.Author, now)
}

func previewPlanCommentDelete(ctx context.Context, tx *db.Queries, params planCommentDeleteParams) (pendingPreview, error) {
	comment, err := plans.GetOwnedComment(ctx, tx, params.ID, params.CommentID)
	if err != nil {
		return pendingPreview{}, err
	}
	return pendingPreview{
		Target: fmt.Sprintf("Comment #%d on %s", params.CommentID, itemLabel(params.ID)),
		Before: comment,
		Diff:   []ChangeDiff{{Field: "Content", Before: comment.Content}},
	}, nil
}

func applyPlanCommentDelete(ctx context.Context, tx *db.Queries, params planCommentDeleteParams, _ int64) (any, error) {
	err := plans.DeleteComment(ctx, tx, params.ID, params.CommentID)
	return planDeleteResult{ID: params.CommentID, Deleted: err == nil}, err
}

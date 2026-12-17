package plans

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/dev-zapi/weekly-reporter/internal/api/respond"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

type DeferItemDraft struct {
	Before Item
	Next   CreateItemDraft
}

func PrepareDeferItem(ctx context.Context, q *db.Queries, id int64) (DeferItemDraft, error) {
	original, err := getItem(ctx, q, id)
	if err != nil {
		return DeferItemDraft{}, err
	}
	if original.Status != "planned" && original.Status != "in_progress" {
		return DeferItemDraft{}, invalid("Only planned or in_progress items can be deferred")
	}
	plan, err := getPeriod(ctx, q, original.PeriodPlanID)
	if err != nil {
		return DeferItemDraft{}, err
	}
	next := Period{Scope: plan.Scope}
	if plan.Scope == "week" {
		next.PeriodStart, next.PeriodEnd = nextWeekPeriodRange(plan.PeriodStart)
	} else {
		key, start, end := nextMonthPeriodRange(monthOrStart(plan.MonthKey, plan.PeriodStart))
		next.PeriodStart, next.PeriodEnd, next.MonthKey = start, end, &key
	}
	var parent *int64
	if original.ParentItemID != nil {
		// A parent can follow a weekly item only if the next week still belongs to that month.
		check, err := validateParentLink(ctx, q, next.Scope, next.PeriodStart, *original.ParentItemID)
		if err != nil {
			return DeferItemDraft{}, err
		}
		if check.OK {
			parent = original.ParentItemID
		}
	}
	return DeferItemDraft{
		Before: toPlanItemJSON(original),
		Next: CreateItemDraft{Period: next, Values: db.InsertPlanItemParams{
			Text: original.Text, Status: "planned", Priority: original.Priority, ProjectScope: original.ProjectScope,
			IsImportant: original.IsImportant, IsUrgent: original.IsUrgent, ParentItemID: parent, DeferredFromItemID: &id,
		}},
	}, nil
}

func DeferItem(ctx context.Context, tx *db.Queries, id, now int64) (Item, error) {
	draft, err := PrepareDeferItem(ctx, tx, id)
	if err != nil {
		return Item{}, err
	}
	item, err := insertDraft(ctx, tx, draft.Next, now)
	if err != nil {
		return Item{}, err
	}
	deferred := "deferred"
	if _, err := tx.UpdatePlanItem(ctx, db.UpdatePlanItemParams{ID: id, UpdatedAt: now, Status: &deferred}); err != nil {
		return Item{}, err
	}
	return item, tx.MarkAgentPlanItemEdited(ctx, id)
}

func deferPlanItemHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := parseIntBase10(chi.URLParam(r, "id"))
		if !ok {
			respond.JSON(w, http.StatusBadRequest, respond.ErrorBody{Error: "Invalid item ID"})
			return
		}
		var result Item
		ctx := r.Context()
		err := deps.Queries.InImmediateTx(ctx, func(tx *db.Queries) error {
			var err error
			result, err = DeferItem(ctx, tx, id, nowUnix())
			return err
		})
		if err != nil {
			operationError(w, err, "Failed to defer plan item", "DEFER_ERROR")
			return
		}
		respond.JSON(w, http.StatusCreated, result)
	}
}

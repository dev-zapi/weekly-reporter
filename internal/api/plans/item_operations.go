package plans

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"

	"github.com/dev-zapi/weekly-reporter/internal/api/respond"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/wiretime"
)

type InputError struct {
	Message string
	Code    string
}

func (e InputError) Error() string { return e.Message }

func invalid(message string) error { return InputError{Message: message} }

type missingResource string

func (e missingResource) Error() string { return string(e) }
func (e missingResource) Unwrap() error { return sql.ErrNoRows }

const (
	itemMissing    missingResource = "Plan item not found"
	periodMissing  missingResource = "Period plan not found"
	commentMissing missingResource = "Comment not found"
)

func operationError(w http.ResponseWriter, err error, fallback, code string) {
	var input InputError
	var missing missingResource
	switch {
	case errors.As(err, &input):
		if input.Code == "" {
			respond.JSON(w, http.StatusBadRequest, respond.ErrorBody{Error: input.Message})
		} else {
			respond.Error(w, http.StatusBadRequest, input.Message, input.Code)
		}
	case errors.As(err, &missing):
		respond.JSON(w, http.StatusNotFound, respond.ErrorBody{Error: missing.Error()})
	default:
		log.Printf("%s: %v", fallback, err)
		respond.Error(w, http.StatusInternalServerError, fallback, code)
	}
}

type Period struct {
	Scope       string  `json:"scope"`
	PeriodStart string  `json:"periodStart"`
	PeriodEnd   string  `json:"periodEnd"`
	MonthKey    *string `json:"monthKey,omitempty"`
}

func periodFromPlan(row db.PeriodPlan) Period {
	return Period{row.Scope, row.PeriodStart, row.PeriodEnd, row.MonthKey}
}

func resolvePeriod(scope, field, value string) (Period, error) {
	instant, ok := parseOffsetInstant(value)
	if !ok {
		fieldCodes := map[string]string{
			"date": "INVALID_DATE", "weekStart": "INVALID_WEEK_START", "weekEnd": "INVALID_WEEK_END", "month": "INVALID_MONTH",
		}
		return Period{}, InputError{
			Message: "Invalid " + field + ": expected an RFC3339 timestamp with an explicit offset, e.g. " + wiretime.InstantExample,
			Code:    fieldCodes[field],
		}
	}
	if scope == "week" {
		start, end := weekPeriodRange(instant)
		return Period{Scope: scope, PeriodStart: start, PeriodEnd: end}, nil
	}
	month, start, end := monthPeriodRange(instant)
	return Period{scope, start, end, &month}, nil
}

func resolveWeek(weekStart, weekEnd string) (Period, error) {
	period, err := resolvePeriod("week", "weekStart", weekStart)
	if err != nil {
		return Period{}, err
	}
	_, err = resolvePeriod("week", "weekEnd", weekEnd)
	return period, err
}

func createPeriod(body map[string]any) (Period, error) {
	scope, _ := asString(body["scope"])
	switch scope {
	case "week":
		if !truthyJSON(body["weekStart"]) || !truthyJSON(body["weekEnd"]) {
			return Period{}, invalid("For week scope, weekStart and weekEnd are required")
		}
		start, _ := asString(body["weekStart"])
		end, _ := asString(body["weekEnd"])
		return resolveWeek(start, end)
	case "month":
		if !truthyJSON(body["month"]) {
			return Period{}, invalid("For month scope, month parameter is required")
		}
		month, _ := asString(body["month"])
		return resolvePeriod("month", "month", month)
	default:
		return Period{}, invalid("Either periodPlanId or scope is required")
	}
}

func getItem(ctx context.Context, q *db.Queries, id int64) (db.PeriodPlanItem, error) {
	item, err := q.GetPlanItem(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		err = itemMissing
	}
	return item, err
}

func getPeriod(ctx context.Context, q *db.Queries, id int64) (db.PeriodPlan, error) {
	period, err := q.GetPeriodPlan(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		err = periodMissing
	}
	return period, err
}

func resolveParent(ctx context.Context, q *db.Queries, period Period, raw any) (*int64, error) {
	if raw == nil {
		return nil, nil
	}
	if msg := parentLinkScopeError(period.Scope); msg != nil {
		return nil, invalid(*msg)
	}
	if unbindableJSON(raw) {
		return nil, fmt.Errorf("parentItemId is not bindable to an integer: %T", raw)
	}
	id, ok := asID(raw)
	if !ok {
		return nil, invalid("parentItemId does not reference an existing item")
	}
	check, err := validateParentLink(ctx, q, period.Scope, period.PeriodStart, id)
	if err != nil {
		return nil, err
	}
	if !check.OK {
		return nil, invalid(check.Error)
	}
	return &id, nil
}

type CreateItemDraft struct {
	Period Period
	PlanID int64
	Values db.InsertPlanItemParams
}

func PrepareCreateItem(ctx context.Context, q *db.Queries, body map[string]any) (CreateItemDraft, error) {
	text, _ := asString(body["text"])
	if isBlankContent(text) {
		return CreateItemDraft{}, invalid("Text is required and cannot be empty")
	}
	project := "work"
	if raw, ok := body["projectScope"]; ok {
		project, _ = asString(raw)
		if project != "work" && project != "personal" {
			return CreateItemDraft{}, invalid(`projectScope must be "work" or "personal"`)
		}
	}
	if err := validatePlanItemPriorityFields(fieldOf(body, "priority"), fieldOf(body, "isImportant"), fieldOf(body, "isUrgent")); err != nil {
		return CreateItemDraft{}, InputError{err.Error, err.Code}
	}

	priority := "normal"
	if value, ok := body["priority"].(string); ok {
		priority = value
	}
	important, _ := body["isImportant"].(bool)
	urgent, _ := body["isUrgent"].(bool)

	var draft CreateItemDraft
	if raw := body["periodPlanId"]; truthyJSON(raw) {
		id, ok := asID(raw)
		if !ok {
			if unbindableJSON(raw) {
				return draft, fmt.Errorf("periodPlanId is not bindable to an integer: %T", raw)
			}
			return draft, periodMissing
		}
		plan, err := getPeriod(ctx, q, id)
		if err != nil {
			return draft, err
		}
		draft.Period, draft.PlanID = periodFromPlan(plan), plan.ID
	} else {
		period, err := createPeriod(body)
		if err != nil {
			return draft, err
		}
		draft.Period = period
	}
	parent, err := resolveParent(ctx, q, draft.Period, body["parentItemId"])
	if err != nil {
		return draft, err
	}
	draft.Values = db.InsertPlanItemParams{
		Text: trimJS(text), Status: "planned", Priority: priority, ProjectScope: project,
		IsImportant: boolToInt(important), IsUrgent: boolToInt(urgent), ParentItemID: parent,
	}
	return draft, nil
}

func insertDraft(ctx context.Context, tx *db.Queries, draft CreateItemDraft, now int64) (Item, error) {
	planID := draft.PlanID
	if planID == 0 {
		period := draft.Period
		plan, err := ensurePeriodPlan(ctx, tx, period.Scope, period.PeriodStart, period.PeriodEnd, period.MonthKey)
		if err != nil {
			return Item{}, err
		}
		planID = plan.ID
	}
	maxPosition, err := tx.MaxPlanItemPosition(ctx, planID)
	if err != nil {
		return Item{}, err
	}
	values := draft.Values
	values.PeriodPlanID, values.Position = planID, maxPosition+1
	values.CreatedAt, values.UpdatedAt = now, now
	item, err := tx.InsertPlanItem(ctx, values)
	return toPlanItemJSON(item), err
}

// CreateItem resolves the period and appends at its current last position.
// Multi-step writes use the transaction supplied by the caller.
func CreateItem(ctx context.Context, tx *db.Queries, body map[string]any, now int64) (Item, error) {
	draft, err := PrepareCreateItem(ctx, tx, body)
	if err != nil {
		return Item{}, err
	}
	return insertDraft(ctx, tx, draft, now)
}

type UpdateItemDraft struct {
	Before    Item
	SetParent bool
	Values    db.UpdatePlanItemWithParentParams
}

func PrepareUpdateItem(ctx context.Context, q *db.Queries, id int64, body map[string]any) (UpdateItemDraft, error) {
	if raw, ok := body["text"]; ok {
		value, ok := asString(raw)
		if !ok || isBlankContent(value) {
			return UpdateItemDraft{}, invalid("Text cannot be empty")
		}
	}
	if raw, ok := body["status"]; ok {
		value, ok := asString(raw)
		if !ok || indexOf(planItemStatuses, value) < 0 {
			return UpdateItemDraft{}, invalid("Invalid status. Must be one of: " + joinComma(planItemStatuses))
		}
	}
	if err := validatePlanItemPriorityFields(fieldOf(body, "priority"), fieldOf(body, "isImportant"), fieldOf(body, "isUrgent")); err != nil {
		return UpdateItemDraft{}, InputError{err.Error, err.Code}
	}
	if raw, ok := body["projectScope"]; ok {
		value, _ := asString(raw)
		if value != "work" && value != "personal" {
			return UpdateItemDraft{}, invalid(`projectScope must be "work" or "personal"`)
		}
	}
	existing, err := getItem(ctx, q, id)
	if err != nil {
		return UpdateItemDraft{}, err
	}
	rawParent, hasParent := body["parentItemId"]
	draft := UpdateItemDraft{Before: toPlanItemJSON(existing), SetParent: hasParent}
	draft.Values.ID = id
	if rawParent != nil {
		childPlan, err := getPeriod(ctx, q, existing.PeriodPlanID)
		if err != nil {
			return UpdateItemDraft{}, err
		}
		parentID, err := resolveParent(ctx, q, periodFromPlan(childPlan), rawParent)
		if err != nil {
			return UpdateItemDraft{}, err
		}
		draft.Values.ParentItemID = parentID
	}
	p := &draft.Values
	err = applyUpdateFields(&p.Text, &p.Status, &p.Priority, &p.IsImportant, &p.IsUrgent, &p.ProjectScope, &p.Position, body)
	return draft, err
}

func UpdateItem(ctx context.Context, tx *db.Queries, id int64, body map[string]any, now int64) (Item, error) {
	draft, err := PrepareUpdateItem(ctx, tx, id, body)
	if err != nil {
		return Item{}, err
	}

	p := draft.Values
	p.UpdatedAt = now
	var updated db.PeriodPlanItem
	if draft.SetParent {
		updated, err = tx.UpdatePlanItemWithParent(ctx, p)
	} else {
		updated, err = tx.UpdatePlanItem(ctx, db.UpdatePlanItemParams{
			ID: p.ID, UpdatedAt: p.UpdatedAt, Text: p.Text, Status: p.Status, Priority: p.Priority,
			IsImportant: p.IsImportant, IsUrgent: p.IsUrgent, ProjectScope: p.ProjectScope, Position: p.Position,
		})
	}
	if err != nil {
		return Item{}, err
	}
	return toPlanItemJSON(updated), tx.MarkAgentPlanItemEdited(ctx, id)
}

type ItemChangeState struct {
	Item  Item
	Links []db.ListPlanItemChangeLinksRow
}

func ReadItemChangeState(ctx context.Context, q *db.Queries, id int64) (ItemChangeState, error) {
	item, err := getItem(ctx, q, id)
	if err != nil {
		return ItemChangeState{}, err
	}
	links, err := q.ListPlanItemChangeLinks(ctx, &id)
	return ItemChangeState{Item: toPlanItemJSON(item), Links: links}, err
}

var ErrItemLinked = errors.New("The plan item has comments, fulfillment evidence, child items, or a deferral successor.")

func DeleteItem(ctx context.Context, tx *db.Queries, id, now int64, requireUnlinked bool) error {
	if requireUnlinked {
		state, err := ReadItemChangeState(ctx, tx, id)
		if err != nil {
			return err
		}
		if len(state.Links) != 0 {
			return ErrItemLinked
		}
	} else if _, err := getItem(ctx, tx, id); err != nil {
		return err
	}
	if err := tx.MarkAgentPlanChildrenEdited(ctx, &id); err != nil {
		return err
	}
	if err := tx.ClearPlanItemChildParents(ctx, db.ClearPlanItemChildParentsParams{UpdatedAt: now, ParentItemID: &id}); err != nil {
		return err
	}
	if err := tx.DeleteEventPlanReferencesByPlanItemID(ctx, id); err != nil {
		return err
	}
	if err := deleteCommentsByPlanItem(ctx, tx, id); err != nil {
		return err
	}
	return tx.DeletePlanItem(ctx, id)
}

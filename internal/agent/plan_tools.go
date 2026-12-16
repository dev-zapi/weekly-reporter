package agent

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/api/plans"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

const (
	planCreateOperation     = "plans.create"
	planCommentAddOperation = "plan_comments.add"
)

var plansTool = aiclient.Tool{
	Name: "plans",
	Description: "List a work week or month, get one plan item, or read its fulfillment events. " +
		"Create a new item only at the user's request. Update, delete and defer propose changes for browser confirmation. " +
		"To record fulfillment use %itemId in a manual event through events.create. Use plans.update separately to change item status.",
	Parameters: json.RawMessage(`{
		"type":"object","required":["operation","params"],"additionalProperties":false,
		"properties":{
			"operation":{"type":"string","enum":["list","get","fulfillment","create","update","delete","defer"]},
			"reason":{"type":"string","description":"Required for create, update, delete and defer."},
			"params":{"type":"object","additionalProperties":false,"properties":{
				"id":{"type":"integer","minimum":1,"description":"Plan item ID for get, fulfillment, update, delete or defer."},
				"scope":{"type":"string","enum":["week","month"],"description":"Required for list or for create without periodPlanId."},
				"date":{"type":"string","description":"For list, any RFC3339 time with offset in the target period. Saturday resolves to the following work week."},
				"weekStart":{"type":"string","description":"Explicit RFC3339 offset time in the work week. Supply with weekEnd for weekly create or list without date."},
				"weekEnd":{"type":"string","description":"RFC3339 time with offset. The work-week bounds are derived from weekStart."},
				"month":{"type":"string","description":"RFC3339 time with offset in the target month. Use for monthly create or list without date."},
				"periodPlanId":{"type":"integer","minimum":1,"description":"Existing period plan ID for create."},
				"text":{"type":"string","description":"Required for create. Optional new text for update."},
				"status":{"type":"string","enum":["planned","in_progress","done","cancelled","deferred"],"description":"Optional new status for update. Use defer to carry an item into the next period."},
				"priority":{"type":"string","enum":["high","normal","low"]},
				"isImportant":{"type":"boolean"},
				"isUrgent":{"type":"boolean"},
				"projectScope":{"type":"string","enum":["work","personal"]},
				"parentItemId":{"type":["integer","null"],"minimum":1,"description":"Month item ID when attaching a week item. Use null in update to detach."},
				"position":{"type":"integer","description":"Optional item position for update."},
				"limit":{"type":"integer","minimum":1,"maximum":25,"description":"Page size for list and fulfillment, default 10."},
				"offset":{"type":"integer","minimum":0,"description":"For list and fulfillment, continue using nextOffset."}
			}}
		}
	}`),
}

var planCommentsTool = aiclient.Tool{
	Name: "plan_comments",
	Description: "List comments including deferral ancestors, append a comment at the user's request, or propose deleting an individual comment. " +
		"Use @eventId to cite an event in a comment. For deletion, use the original planItemId from the comment.",
	Parameters: json.RawMessage(`{
		"type":"object","required":["operation","params"],"additionalProperties":false,
		"properties":{
			"operation":{"type":"string","enum":["list","add","delete"]},
			"reason":{"type":"string","description":"Required for add and delete."},
			"params":{"type":"object","required":["id"],"additionalProperties":false,"properties":{
				"id":{"type":"integer","minimum":1,"description":"Plan item ID."},
				"commentId":{"type":"integer","minimum":1,"description":"Comment ID for delete."},
				"content":{"type":"string","description":"Comment text for add."},
				"limit":{"type":"integer","minimum":1,"maximum":25,"description":"List page size, default 10."},
				"offset":{"type":"integer","minimum":0,"description":"Continue listing using nextOffset."}
			}}
		}
	}`),
}

func (s *Service) runPlanTool(
	ctx context.Context, prepared PreparedTurn, turn *Turn, record *ToolRecord, operation string,
	input toolInput, evidence *ChangeEvidence, save func(*db.Queries) error,
) error {
	switch operation {
	case "plans.list", "plans.get", "plans.fulfillment", "plan_comments.list":
		if input.Reason != "" {
			record.Error = operation + " accepts only operation and params"
			return nil
		}
		receipt, err := s.readPlanTool(ctx, operation, input.Params)
		if err != nil {
			record.Error = err.Error()
		}
		record.Receipt = receipt
		return nil
	}
	reason := strings.TrimSpace(input.Reason)
	if len(reason) == 0 || len(reason) > 2000 {
		record.Error = "A write reason of 1–2000 bytes is required."
		return nil
	}

	params, err := decodePlanWrite(operation, input.Params, prepared.sessionID, turn.ID)
	if err != nil {
		record.Error = err.Error()
		return nil
	}
	if operation == planCreateOperation || operation == planCommentAddOperation {
		return s.appendPlan(ctx, prepared, turn, record, operation, params, reason, evidence, save)
	}
	return s.proposeChange(ctx, prepared.sessionID, turn, record, operation, params, reason, evidence, save)
}

type planPageParams struct {
	Offset int `json:"offset"`
	Limit  int `json:"limit"`
}

func (p planPageParams) valid() bool { return p.Offset >= 0 && p.Limit >= 1 && p.Limit <= 25 }

func (p planPageParams) next(count int) *int {
	if p.Offset >= count-p.Limit {
		return nil
	}
	return ptr(p.Offset + p.Limit)
}

func (s *Service) readPlanTool(ctx context.Context, operation string, raw json.RawMessage) (*ReadReceipt, error) {
	source := "Period plans"
	var result any
	var err error
	switch operation {
	case "plans.list":
		params := struct {
			plans.ListParams
			planPageParams
		}{planPageParams: planPageParams{Limit: 10}}
		if err := decodeObject(string(raw), &params); err != nil || !params.valid() {
			return nil, errors.New("plans.list requires a period, an optional limit from 1 through 25, and a nonnegative offset")
		}
		switch params.Scope {
		case "week":
			if params.Month != "" || (params.Date != "" && (params.WeekStart != "" || params.WeekEnd != "")) {
				return nil, errors.New("Specify the weekly period with date or weekStart and weekEnd")
			}
		case "month":
			if params.WeekStart != "" || params.WeekEnd != "" || (params.Month != "" && params.Date != "") {
				return nil, errors.New("Specify the monthly period with month or date")
			}
		}
		result, err = plans.List(ctx, s.queries, params.ListParams, params.Offset, params.Limit)
	case "plans.get":
		var params planIDParams
		if err := decodeObject(string(raw), &params); err != nil || params.ID < 1 {
			return nil, errors.New("plans.get requires a positive id")
		}
		result, err = plans.GetItem(ctx, s.queries, params.ID)
	case "plans.fulfillment", "plan_comments.list":
		params := struct {
			planIDParams
			planPageParams
		}{planPageParams: planPageParams{Limit: 10}}
		if err := decodeObject(string(raw), &params); err != nil || params.ID < 1 || !params.valid() {
			return nil, fmt.Errorf("%s requires a positive id, an optional limit from 1 through 25, and a nonnegative offset", operation)
		}
		if operation == "plan_comments.list" {
			source = "Plan item comments"
			comments, readErr := plans.ListComments(ctx, s.queries, params.ID)
			comments.Comments = readPage(comments.Comments, params.Offset, params.Limit)
			result, err = struct {
				plans.CommentPage
				NextOffset *int `json:"nextOffset,omitempty"`
			}{comments, params.next(comments.CommentCount)}, readErr
		} else {
			events, readErr := plans.Fulfillment(ctx, s.queries, params.ID)
			result, err = struct {
				Events     []plans.FulfillmentEvent `json:"events"`
				NextOffset *int                     `json:"nextOffset,omitempty"`
			}{readPage(events, params.Offset, params.Limit), params.next(len(events))}, readErr
		}
	}

	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || isPlanInputError(err) {
			return nil, err
		}
		log.Printf("Agent %s failed: %v", operation, err)
		return nil, errors.New("Could not read " + operation)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, errors.New("Could not encode " + operation)
	}
	if len(encoded) > 20_000 {
		return nil, errors.New("The plan read exceeds the model response budget. Request a smaller page or read an individual item.")
	}
	return &ReadReceipt{Operation: operation, Source: source, Result: encoded, Untrusted: true}, nil
}

func decodePlanWrite(operation string, raw json.RawMessage, sessionID, turnID int64) (any, error) {
	switch operation {
	case planCreateOperation, "plans.update":
		return decodePlanFields(operation, raw)
	case "plans.delete", "plans.defer":
		var params planIDParams
		if err := decodeObject(string(raw), &params); err != nil || params.ID < 1 {
			return nil, fmt.Errorf("%s requires a positive id", operation)
		}
		return params, nil
	case planCommentAddOperation:
		var params struct {
			planIDParams
			Content string `json:"content"`
		}
		if err := decodeObject(string(raw), &params); err != nil || params.ID < 1 {
			return nil, errors.New("plan_comments.add requires a positive id and content")
		}
		content, err := plans.NormalizeComment(params.Content)
		if err != nil {
			return nil, err
		}
		return planCommentAddParams{
			ID: params.ID, Content: content, Author: fmt.Sprintf("System Agent (session %d, turn %d)", sessionID, turnID),
		}, nil
	case "plan_comments.delete":
		var params planCommentDeleteParams
		if err := decodeObject(string(raw), &params); err != nil || params.ID < 1 || params.CommentID < 1 {
			return nil, errors.New("plan_comments.delete requires positive id and commentId")
		}
		return params, nil
	default:
		return nil, fmt.Errorf("unsupported tool operation %q", operation)
	}
}

func decodePlanFields(operation string, raw json.RawMessage) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var fields map[string]any
	if !json.Valid(raw) || decoder.Decode(&fields) != nil || fields == nil {
		return nil, fmt.Errorf("%s requires a params object", operation)
	}
	create := operation == planCreateOperation
	for name, value := range fields {
		valid := false
		switch name {
		case "text", "priority", "projectScope":
			_, valid = value.(string)
		case "status":
			_, valid = value.(string)
			valid = valid && !create
		case "scope", "weekStart", "weekEnd", "month":
			_, valid = value.(string)
			valid = valid && create
		case "isImportant", "isUrgent":
			_, valid = value.(bool)
		case "id":
			valid = !create && positivePlanID(value)
		case "periodPlanId":
			valid = create && positivePlanID(value)
		case "parentItemId":
			valid = value == nil || positivePlanID(value)
		case "position":
			_, ok := planNumber(value)
			valid = !create && ok
		}
		if !valid {
			return nil, fmt.Errorf("invalid %s parameter %q", operation, name)
		}
	}

	if create {
		if text, ok := fields["text"].(string); !ok || strings.TrimSpace(text) == "" {
			return nil, errors.New("plans.create requires text")
		}
		periodFields := 0
		for _, field := range []string{"scope", "weekStart", "weekEnd", "month"} {
			if _, ok := fields[field]; ok {
				periodFields++
			}
		}
		switch fields["scope"] {
		case "week":
			if periodFields != 3 || fields["weekStart"] == nil || fields["weekEnd"] == nil || fields["periodPlanId"] != nil {
				return nil, errors.New("For weekly creation, supply only scope, weekStart and weekEnd to select the period")
			}
		case "month":
			if periodFields != 2 || fields["month"] == nil || fields["periodPlanId"] != nil {
				return nil, errors.New("For monthly creation, supply only scope and month to select the period")
			}
		default:
			if periodFields != 0 || fields["periodPlanId"] == nil {
				return nil, errors.New("plans.create requires an existing periodPlanId or a week or month period")
			}
		}
		return fields, nil
	}
	id, _ := planNumber(fields["id"])
	delete(fields, "id")
	if id < 1 || len(fields) == 0 {
		return nil, errors.New("plans.update requires a positive id and at least one field to update")
	}
	return planUpdateParams{ID: id, Fields: fields}, nil
}

func planNumber(value any) (int64, bool) {
	n, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	id, err := n.Int64()
	return id, err == nil
}

func positivePlanID(value any) bool {
	id, ok := planNumber(value)
	return ok && id > 0
}

func (s *Service) appendPlan(
	ctx context.Context, prepared PreparedTurn, turn *Turn, record *ToolRecord, operation string, params any,
	reason string, evidence *ChangeEvidence, save func(*db.Queries) error,
) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	key := appendKey(turn.ID, operation, raw)
	if evidence != nil && !planAppendFromMessage(turn.Message, params) {
		if found, err := s.reuseAppend(ctx, record, key, save); found || err != nil {
			return err
		}
		return s.proposeChange(ctx, prepared.sessionID, turn, record, operation, params, reason, evidence, save)
	}

	now := s.now()
	return s.executeAppend(ctx, prepared.sessionID, record, key, reason, now, save, func(tx *db.Queries) (int64, any, error) {
		switch params := params.(type) {
		case planCommentAddParams:
			comment, err := plans.AddComment(ctx, tx, params.ID, params.Content, &params.Author, now.Unix())
			return comment.ID, comment, err
		case map[string]any:
			item, err := plans.CreateItem(ctx, tx, params, now.Unix())
			return item.ID, item, err
		default:
			return 0, nil, fmt.Errorf("unsupported append operation %q", operation)
		}
	})
}

func planAppendFromMessage(message string, params any) bool {
	message = strings.Join(strings.Fields(message), " ")
	contains := func(text string) bool {
		text = strings.Join(strings.Fields(text), " ")
		return text != "" && strings.Contains(message, text)
	}
	containsID := func(id string) bool {
		return regexp.MustCompile(`(?i)(^|[^[:alnum:]])(?:#|%|(?:item|plan|id)[[:space:]#]+)` + id + `([^0-9]|$)`).MatchString(message)
	}
	switch params := params.(type) {
	case planCommentAddParams:
		return contains(params.Content) && containsID(fmt.Sprint(params.ID))
	case map[string]any:
		for field, value := range params {
			switch field {
			case "scope":
				continue
			case "periodPlanId", "parentItemId":
				if value != nil && !containsID(fmt.Sprint(value)) {
					return false
				}
			default:
				if !contains(fmt.Sprint(value)) {
					return false
				}
			}
		}
		return true
	}
	return false
}

func undoPlanAppend(ctx context.Context, tx *db.Queries, row db.AgentWriteReceipt, now int64) error {
	switch row.Operation {
	case planCreateOperation:
		err := plans.DeleteItem(ctx, tx, row.ResourceID, now, true)
		if errors.Is(err, plans.ErrItemLinked) {
			return fmt.Errorf("%w %s", ErrUndoConflict, err)
		}
		return err
	case planCommentAddOperation:
		var comment plans.Comment
		if err := json.Unmarshal([]byte(row.ResultJson), &comment); err != nil {
			return err
		}
		return plans.DeleteComment(ctx, tx, comment.PlanItemID, row.ResourceID)
	default:
		return ErrUndoConflict
	}
}

package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/api/events"
	"github.com/dev-zapi/weekly-reporter/internal/api/tags"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/engine/tools"
	"github.com/dev-zapi/weekly-reporter/internal/wiretime"
)

var agentTools = []aiclient.Tool{
	skillsTool,
	templatesTool,
	stylesTool,
	eventTool,
	plansTool,
	planCommentsTool,
	collectSourcesTool,
	reportsTool,
	annotationTool,
	reportHistoryListTool,
	reportHistoryContentTool,
	{
		Name:        "tags",
		Description: "List timeline tags and their event counts. Propose a global tag rename or removal for browser review.",
		Parameters: json.RawMessage(`{
		  "type":"object","required":["operation","params"],"additionalProperties":false,
		  "properties":{
		    "operation":{"type":"string","enum":["list","rename","delete"]},
		    "reason":{"type":"string","description":"Required for rename and delete."},
		    "params":{"type":"object","additionalProperties":false,"properties":{
		      "from":{"type":"string","description":"Current name for rename, without #."},
		      "to":{"type":"string","description":"Target name for rename, without #."},
		      "name":{"type":"string","description":"Tag name for delete, without #."},
		      "after":{"type":"string","description":"For list, pass nextAfter to continue."},
		      "limit":{"type":"integer","minimum":1,"maximum":25,"description":"List page size, default 10."}
		    }}
		  }
		}`),
	},
	{
		Name:        "pending_changes",
		Description: "Read proposed changes and confirmation or discard receipts from the current session.",
		Parameters: json.RawMessage(`{
		  "type":"object","required":["operation","params"],"additionalProperties":false,
		  "properties":{
		    "operation":{"type":"string","enum":["list","get"]},
		    "params":{"type":"object","additionalProperties":false,"properties":{
		      "id":{"type":"integer","minimum":1,"description":"Change ID for get."},
		      "before":{"type":"integer","minimum":1,"description":"Continue list from its before cursor."},
		      "status":{"type":"string","enum":["pending","confirmed","discarded"],"description":"Optional filter for list."}
		    }}
		  }
		}`),
	},
}

type toolInput struct {
	Operation string          `json:"operation"`
	Params    json.RawMessage `json:"params"`
	Reason    string          `json:"reason"`
}

func (s *Service) runTool(
	ctx context.Context, prepared PreparedTurn, turn *Turn, record *ToolRecord,
	evidence *ChangeEvidence, save func(*db.Queries) error,
) error {
	if record.Name == tools.ReportListToolName || record.Name == tools.ReportContentToolName {
		return s.readReportHistory(ctx, record)
	}
	var input toolInput
	if err := decodeObject(record.Input, &input); err != nil {
		record.Error = fmt.Sprintf("invalid %s arguments: %v", record.Name, err)
		return nil
	}
	if params := strings.TrimSpace(string(input.Params)); !strings.HasPrefix(params, "{") {
		record.Error = "params must be an object"
		return nil
	}

	if record.Name == reportsTool.Name {
		return s.runReportTool(ctx, prepared, turn, record, input, evidence, save)
	}
	operation := record.Name + "." + input.Operation
	switch operation {
	case syncOperation:
		return s.proposeSync(ctx, prepared, turn, record, input, evidence, save)
	case "templates.create", "templates.clone", "templates.update", "templates.delete",
		"ai_styles.create", "ai_styles.update", "ai_styles.delete", "ai_styles.set_default":
		var params materialArgs
		if err := json.Unmarshal(input.Params, &params); err != nil {
			record.Error = "params must be an object"
			return nil
		}
		return s.proposeChange(ctx, prepared.sessionID, turn, record, operation, params, input.Reason, evidence, save)
	case "events.create":
		return s.appendManualEvent(ctx, prepared, turn, record, input.Params, input.Reason, evidence, save)
	case "events.update", "events.delete", "tags.rename", "tags.delete":
		params, err := decodePendingParams(operation, input.Params)
		if err != nil {
			record.Error = err.Error()
			return nil
		}
		return s.proposeChange(ctx, prepared.sessionID, turn, record, operation, params, input.Reason,
			evidence, save)
	case "events.list", "events.get", "events.heatmap", "events.references", "tags.list",
		"collect_sources.list", "collect_sources.get", "templates.list", "templates.get", "ai_styles.list", "ai_styles.get",
		"pending_changes.list", "pending_changes.get":
		if input.Reason != "" {
			record.Error = operation + " accepts only operation and params"
			return nil
		}
		receipt, err := s.readTool(ctx, prepared, operation, input.Params)
		if errors.Is(err, sql.ErrNoRows) {
			record.Error = "The requested record was not found."
		} else if err != nil {
			record.Error = err.Error()
		}
		record.Receipt = receipt
	case "plans.list", "plans.get", "plans.fulfillment", "plans.create", "plans.update", "plans.delete", "plans.defer",
		"plan_comments.list", "plan_comments.add", "plan_comments.delete":
		return s.runPlanTool(ctx, prepared, turn, record, operation, input, evidence, save)
	default:
		record.Error = fmt.Sprintf("unsupported tool operation %q", operation)
	}
	return nil
}

func decodePendingParams(operation string, raw json.RawMessage) (any, error) {
	switch operation {
	case "events.update":
		var input struct {
			eventIDParams
			Content     *string `json:"content"`
			EventTime   *string `json:"eventTime"`
			IsImportant *bool   `json:"isImportant"`
		}
		if err := decodeObject(string(raw), &input); err != nil || input.ID < 1 ||
			(input.Content == nil && input.EventTime == nil && input.IsImportant == nil) {
			return nil, errors.New("events.update requires a positive id and at least one of content, eventTime or isImportant")
		}
		params := eventUpdateParams{ID: input.ID, Content: input.Content, IsImportant: input.IsImportant}
		if input.Content != nil {
			if err := events.ValidateManualContent(*input.Content); err != nil {
				return nil, err
			}
		}
		if input.EventTime != nil {
			date, ok := wiretime.ParseOffsetInstant(*input.EventTime)
			if !ok {
				return nil, errors.New("eventTime " + wiretime.DateFilterFormatMessage)
			}
			params.EventTime = ptr(date.Instant.Unix())
		}
		return params, nil
	case "events.delete":
		var params eventIDParams
		if err := decodeObject(string(raw), &params); err != nil || params.ID < 1 {
			return nil, errors.New("events.delete requires a positive id")
		}
		return params, nil
	case "tags.rename":
		var params tagRenameParams
		if err := decodeObject(string(raw), &params); err != nil || !tags.IsValidTagName(params.From) ||
			!tags.IsValidTagName(params.To) || params.From == params.To {
			return nil, errors.New("tags.rename requires two distinct valid tag names, from and to")
		}
		return params, nil
	case "tags.delete":
		var params tagDeleteParams
		if err := decodeObject(string(raw), &params); err != nil || !tags.IsValidTagName(params.Name) {
			return nil, errors.New("tags.delete requires a valid tag name")
		}
		return params, nil
	default:
		return nil, fmt.Errorf("unsupported pending change operation %q", operation)
	}
}

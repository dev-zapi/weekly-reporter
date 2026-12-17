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

var tagsTool = aiclient.Tool{
	Name:        "tags",
	Description: "List timeline tags and their event counts. Propose a global tag rename or removal for browser review.",
	Parameters: json.RawMessage(`{
		  "type":"object","required":["operation","params"],"additionalProperties":false,
		  "properties":{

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
}

var pendingChangesTool = aiclient.Tool{
	Name:        "pending_changes",
	Description: "Read proposed changes and confirmation or discard receipts from the current session.",
	Parameters: json.RawMessage(`{
		  "type":"object","required":["operation","params"],"additionalProperties":false,
		  "properties":{

		    "params":{"type":"object","additionalProperties":false,"properties":{
		      "id":{"type":"integer","minimum":1,"description":"Change ID for get."},
		      "before":{"type":"integer","minimum":1,"description":"Continue list from its before cursor."},
		      "status":{"type":"string","enum":["pending","confirmed","discarded"],"description":"Optional filter for list."}
		    }}
		  }
		}`),
}

var agentSessionsTool = aiclient.Tool{
	Name:        "agent_sessions",
	Description: "List session headers or get the current session header. Neither operation loads conversation content.",
	Parameters: json.RawMessage(`{
		"type":"object","required":["operation","params"],"additionalProperties":false,
		"properties":{
			"params":{"type":"object","additionalProperties":false,"properties":{
				"id":{"type":"integer","minimum":1,"description":"Current session ID for get. Defaults to the current session."},
				"before":{"type":"integer","minimum":1,"description":"Continue list using its before cursor."},
				"archived":{"type":"boolean","description":"List archived sessions when true. Defaults to active."}
			}}
		}
	}`),
}

type operationPolicy uint8

const (
	readOnly operationPolicy = iota
	ordinaryAppend
	browserReview
	separateConfirmation
)

type operationHandler func(*Service, context.Context, PreparedTurn, *Turn, *ToolRecord, string, toolInput, *ChangeEvidence, func(*db.Queries) error) error

type registeredOperation struct {
	name   string
	policy operationPolicy
	run    operationHandler
	review pendingOperation
}

var (
	agentTools           []aiclient.Tool
	registeredOperations = map[string]registeredOperation{}
)

func init() {
	bind := func(policy operationPolicy, run operationHandler, names ...string) []registeredOperation {
		operations := make([]registeredOperation, 0, len(names))
		for _, name := range names {
			operations = append(operations, registeredOperation{name: name, policy: policy, run: run})
		}
		return operations
	}
	reads := func(names ...string) []registeredOperation { return bind(readOnly, (*Service).runReadTool, names...) }
	pending := func(policy operationPolicy, name string, run operationHandler, review pendingOperation) []registeredOperation {
		return []registeredOperation{{name: name, policy: policy, run: run, review: review}}
	}
	plan := (*Service).runPlanTool
	report := (*Service).runReportTool
	change := (*Service).runEventTagChange
	material := (*Service).runMaterialChange
	agentTools = []aiclient.Tool{skillsTool, reportHistoryListTool, reportHistoryContentTool}
	registerTool(eventTool,
		reads("list", "get", "heatmap", "references"),
		pending(ordinaryAppend, "create", (*Service).runManualAppend, pendingOperation{previewEventCreate, applyEventCreate}),
		pending(browserReview, "update", change, pendingOperation{previewEventUpdate, applyEventUpdate}),
		pending(browserReview, "delete", change, pendingOperation{previewEventDelete, applyEventDelete}))
	registerTool(tagsTool, reads("list"),
		pending(browserReview, "rename", change, pendingOperation{previewTagRename, applyTagRename}),
		pending(browserReview, "delete", change, pendingOperation{previewTagDelete, applyTagDelete}))
	registerTool(plansTool,
		bind(readOnly, plan, "list", "get", "fulfillment"),
		pending(ordinaryAppend, "create", plan, planPending(previewPlanCreate, applyPlanCreate)),
		pending(browserReview, "update", plan, planPending(previewPlanUpdate, applyPlanUpdate)),
		pending(browserReview, "delete", plan, planPending(previewPlanDelete, applyPlanDelete)),
		pending(browserReview, "defer", plan, planPending(previewPlanDefer, applyPlanDefer)))
	registerTool(planCommentsTool, bind(readOnly, plan, "list"),
		pending(ordinaryAppend, "add", plan, planPending(previewPlanCommentAdd, applyPlanCommentAdd)),
		pending(browserReview, "delete", plan, planPending(previewPlanCommentDelete, applyPlanCommentDelete)))
	registerTool(collectSourcesTool, reads("list", "get"),
		pending(separateConfirmation, "sync", (*Service).runSyncProposal, pendingOperation{preview: previewSync}))
	registerTool(templatesTool, reads("list", "get"),
		pending(browserReview, "create", material, materialOperation("create", prepareTemplateChange)),
		pending(browserReview, "clone", material, materialOperation("clone", prepareTemplateChange)),
		pending(browserReview, "update", material, materialOperation("update", prepareTemplateChange)),
		pending(browserReview, "delete", material, materialOperation("delete", prepareTemplateChange)))
	registerTool(stylesTool, reads("list", "get"),
		pending(browserReview, "create", material, materialOperation("create", prepareStyleChange)),
		pending(browserReview, "update", material, materialOperation("update", prepareStyleChange)),
		pending(browserReview, "delete", material, materialOperation("delete", prepareStyleChange)),
		pending(browserReview, "set_default", material, materialOperation("set_default", prepareStyleChange)))
	registerTool(reportsTool, bind(readOnly, report, "list", "search", "get", "preview", "read_writing_inputs"),
		pending(ordinaryAppend, "create", report, pendingOperation{previewReportCreate, applyReportCreate}),
		pending(browserReview, "update", report, pendingOperation{previewReportUpdate, applyReportUpdate}),
		pending(browserReview, "delete", report, pendingOperation{previewReportDelete, applyReportDelete}),
		pending(browserReview, "regenerate_source", report, pendingOperation{previewSourceRegeneration, applySourceRegeneration}))
	annotationTool = registerTool(annotationTool, bind(readOnly, nil, "list", "get"),
		pending(ordinaryAppend, "reply", nil, planPending(previewAnnotationReply,
			func(ctx context.Context, tx *db.Queries, params annotationReplyParams, now int64) (any, error) {
				return applyAnnotationReply(ctx, tx, params, now)
			})))
	registerTool(agentSessionsTool, reads("list", "get"))
	registerTool(pendingChangesTool, reads("list", "get"))
}

func registerTool(tool aiclient.Tool, operationGroups ...[]registeredOperation) aiclient.Tool {
	var names []string
	hasWrite := false
	for _, group := range operationGroups {
		for _, operation := range group {
			names = append(names, operation.name)
			registeredOperations[tool.Name+"."+operation.name] = operation
			hasWrite = hasWrite || operation.policy != readOnly
		}
	}
	var schema map[string]json.RawMessage
	var properties map[string]json.RawMessage
	if json.Unmarshal(tool.Parameters, &schema) != nil || json.Unmarshal(schema["properties"], &properties) != nil {
		panic("invalid tool schema: " + tool.Name)
	}
	properties["operation"], _ = json.Marshal(map[string]any{"type": "string", "enum": names})
	if hasWrite {
		properties["reason"] = json.RawMessage(`{"type":"string","description":"Required only for write operations."}`)
	}
	schema["properties"], _ = json.Marshal(properties)
	tool.Parameters, _ = json.Marshal(schema)
	agentTools = append(agentTools, tool)
	return tool
}

func pendingOperationFor(operation string) (pendingOperation, bool) {
	spec, ok := registeredOperations[operation]
	return spec.review, ok && spec.review.preview != nil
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

	operation := record.Name + "." + input.Operation
	spec, ok := registeredOperations[operation]
	if !ok || spec.run == nil {
		record.Error = fmt.Sprintf("unsupported tool operation %q", operation)
		return nil
	}
	if !spec.validateReason(record, input) {
		return nil
	}
	return spec.run(s, ctx, prepared, turn, record, operation, input, evidence, save)
}

func (spec registeredOperation) validateReason(record *ToolRecord, input toolInput) bool {
	if spec.policy == readOnly && input.Reason != "" {
		record.Error = record.Name + "." + input.Operation + " accepts only operation and params"
		return false
	}
	if spec.policy != readOnly {
		reason := strings.TrimSpace(input.Reason)
		if len(reason) == 0 || len(reason) > 2000 {
			record.Error = "A write reason of 1–2000 bytes is required."
			return false
		}
	}
	return true
}

func (s *Service) runReadTool(ctx context.Context, prepared PreparedTurn, _ *Turn, record *ToolRecord,
	operation string, input toolInput, _ *ChangeEvidence, _ func(*db.Queries) error) error {
	receipt, err := s.readTool(ctx, prepared, operation, input.Params)
	if errors.Is(err, sql.ErrNoRows) {
		record.Error = "The requested record was not found."
	} else if err != nil {
		record.Error = err.Error()
	}
	record.Receipt = receipt
	return nil
}

func (s *Service) runEventTagChange(ctx context.Context, prepared PreparedTurn, turn *Turn, record *ToolRecord,
	operation string, input toolInput, evidence *ChangeEvidence, save func(*db.Queries) error) error {
	params, err := decodePendingParams(operation, input.Params)
	if err != nil {
		record.Error = err.Error()
		return nil
	}
	return s.proposeChange(ctx, prepared.sessionID, turn, record, operation, params, input.Reason, evidence, save)
}

func (s *Service) runMaterialChange(ctx context.Context, prepared PreparedTurn, turn *Turn, record *ToolRecord,
	operation string, input toolInput, evidence *ChangeEvidence, save func(*db.Queries) error) error {
	var params materialArgs
	if err := json.Unmarshal(input.Params, &params); err != nil {
		record.Error = "params must be an object"
		return nil
	}
	return s.proposeChange(ctx, prepared.sessionID, turn, record, operation, params, input.Reason, evidence, save)
}

func (s *Service) runManualAppend(ctx context.Context, prepared PreparedTurn, turn *Turn, record *ToolRecord,
	_ string, input toolInput, evidence *ChangeEvidence, save func(*db.Queries) error) error {
	return s.appendManualEvent(ctx, prepared, turn, record, input.Params, input.Reason, evidence, save)
}

func (s *Service) runSyncProposal(ctx context.Context, prepared PreparedTurn, turn *Turn, record *ToolRecord,
	_ string, input toolInput, evidence *ChangeEvidence, save func(*db.Queries) error) error {
	return s.proposeSync(ctx, prepared, turn, record, input, evidence, save)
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

package agent

import (
	"context"
	"encoding/json"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/engine/tools"
)

const writingInstructions = `You are preparing a final weekly report for the report, audience and receipt in Writing materials.
The sourceDraft is the sole source of current-period facts. The user's message supplies editing requirements. Use the selected template, style and generation instructions for writing. Prior candidates and same-audience historical finals are references only. Verify every retained current-period fact against sourceDraft.
Provide a complete Markdown candidate with propose_final_report once per turn. Use the supplied reportId, audience and receiptId exactly. Never claim a candidate is adopted until the user reviews it.
If emptySourceDraft is true, explain that the selected audience needs a source draft. To change a report, audience, template or style within this turn, read new writing inputs first.`

const enterWritingInstructions = `For a request to write or revise a final report, identify the requested report and audience, then call reports.read_writing_inputs with that explicit target. The server will start a separate writing request using that receipt. If the target remains ambiguous after checking the available context, ask which report or audience to use.`

var writingTools = []aiclient.Tool{
	scopedHistoryTool(reportHistoryListTool),
	scopedHistoryTool(reportHistoryContentTool),
	finalProposalTool,
	{
		Name:        "reports",
		Description: "Read fresh writing inputs to switch writing target, template or style.",
		Parameters: json.RawMessage(`{
		  "type":"object","additionalProperties":false,"required":["operation","params"],
		  "properties":{
		    "operation":{"const":"read_writing_inputs"},
		    "params":{"type":"object","additionalProperties":false,"required":["id","audience"],"properties":{
		      "id":{"type":"integer","minimum":1},
		      "audience":{"type":"string","enum":["leadership","personal"]},
		      "templateId":{"type":"string"},
		      "styleKey":{"type":"string"}
		    }}
		  }
		}`),
	},
}

func scopedHistoryTool(tool aiclient.Tool) aiclient.Tool {
	var schema struct {
		Type                 string                     `json:"type"`
		AdditionalProperties bool                       `json:"additionalProperties"`
		Required             []string                   `json:"required"`
		Properties           map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(tool.Parameters, &schema); err != nil {
		panic(err)
	}
	delete(schema.Properties, "audience")
	delete(schema.Properties, "relativeToReportId")
	schema.Required = []string{}
	if tool.Name == tools.ReportContentToolName {
		schema.Required = []string{"reportId"}
	}
	tool.Description += " The server selects the current writing audience and relative report."
	tool.Parameters, _ = json.Marshal(schema)
	return tool
}

func (s *Service) writingContext(ctx context.Context, sessionID int64, turn *Turn, material WritingMaterialReceipt, budget int) ([]aiclient.TranscriptMessage, int, error) {
	raw, err := json.Marshal(material)
	if err != nil {
		return nil, 0, err
	}
	current := aiclient.TranscriptMessage{Role: "user", Text: "Writing materials:\n" + string(raw) + "\n\nUser request:\n" + turn.Message}
	size := len(writingInstructions) + len(current.Text) + 2*messageOverhead
	if size > budget {
		return nil, 0, errContextLimit
	}
	rows, err := s.queries.ListAgentWritingHistory(ctx, db.ListAgentWritingHistoryParams{
		SessionID: sessionID, ReportID: material.ReportID, VariantID: material.VariantID,
		Audience: material.Audience, SourceRevision: material.SourceRevision,
	})
	if err != nil {
		return nil, 0, err
	}
	history := make([]aiclient.TranscriptMessage, 0, len(rows)+1)
	for _, row := range rows {
		raw, err := json.Marshal(struct {
			ProposalRef
			Content string `json:"content"`
		}{proposalRef(row), row.Content})
		if err != nil {
			return nil, 0, err
		}
		message := "Previous candidate and recorded review status:\n" + string(raw)
		if size+len(message)+messageOverhead > budget {
			break
		}
		history = append(history, aiclient.TranscriptMessage{Role: "assistant", Text: message})
		size += len(message) + messageOverhead
	}
	// The base request begins with the user's target and edit request.
	return append([]aiclient.TranscriptMessage{current}, history...), size, nil
}

func (s *Service) runScopedWritingTool(ctx context.Context, prepared PreparedTurn, turn *Turn, record *ToolRecord, material WritingMaterialReceipt, save func(*db.Queries) error) error {
	switch record.Name {
	case tools.ReportListToolName, tools.ReportContentToolName:
		var params map[string]json.RawMessage
		if err := decodeObject(record.Input, &params); err != nil || params == nil {
			record.Error, record.ErrorCode = "Provide valid report history arguments.", tools.ErrorCodeInvalidQuery
			return nil
		}
		if provided, ok := params["audience"]; ok {
			var audience string
			if json.Unmarshal(provided, &audience) != nil || audience != material.Audience {
				record.Error, record.ErrorCode = "History must match the selected writing audience.", tools.ErrorCodeInvalidQuery
				return nil
			}
			delete(params, "audience")
		}
		// A relative history search always uses the report in the receipt.
		delete(params, "relativeToReportId")
		var relation string
		if record.Name == tools.ReportListToolName && json.Unmarshal(params["relation"], &relation) == nil && relation == "previous_adjacent" {
			params["relativeToReportId"], _ = json.Marshal(material.ReportID)
		}
		raw, err := json.Marshal(params)
		if err != nil {
			return err
		}
		result, err := queryReportHistory(ctx, s.queries, tools.ReportHistoryScope{ReportID: material.ReportID, Audience: material.Audience}, record.Name, raw)
		if err != nil {
			record.Error, record.ErrorCode = err.Error(), tools.ErrorCodeInvalidQuery
			return nil
		}
		return setReportRead(record, record.Name, "Historical report reference", result, nil)
	case "reports":
		var input toolInput
		if err := decodeObject(record.Input, &input); err == nil && input.Operation == "read_writing_inputs" && input.Reason == "" {
			return s.readWritingMaterial(ctx, prepared, turn, record, input.Params, save)
		}
	}
	record.Error = "This tool is unavailable while writing a final report."
	record.ErrorCode = "WRITING_TOOL_UNAVAILABLE"
	return nil
}

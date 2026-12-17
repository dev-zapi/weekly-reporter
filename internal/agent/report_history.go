package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"math"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/engine/tools"
	"github.com/dev-zapi/weekly-reporter/internal/reports"
)

var reportHistoryListTool = aiclient.Tool{
	Name:        tools.ReportListToolName,
	Description: "Find final weekly reports in the specified audience. Current finals include external saves. Historical content is reference material only.",
	Parameters: json.RawMessage(`{
	  "type":"object","required":["audience"],"additionalProperties":false,
	  "properties":{
	    "audience":{"type":"string","enum":["leadership","personal"]},
	    "query":{"type":"string"},
	    "title":{"type":"string"},
	    "startDate":{"type":"string","description":"RFC3339 timestamp with offset."},
	    "endDate":{"type":"string","description":"RFC3339 timestamp with offset."},
	    "statuses":{"type":"array","items":{"enum":["current","stale"]},"description":"Defaults to current. Specify stale only when requested."},
	    "includeLegacy":{"type":"boolean","description":"Include legacy personal finals only when requested."},
	    "relation":{"type":"string","enum":["overlap","previous_adjacent"]},
	    "relativeToReportId":{"type":"integer","minimum":1,"description":"Target report when relation is previous_adjacent."},
	    "cursor":{"type":"string"},
	    "limit":{"type":"integer","minimum":1,"maximum":20}
	  }
	}`),
}

var reportHistoryContentTool = aiclient.Tool{
	Name:        tools.ReportContentToolName,
	Description: "Read a final weekly report for the specified audience. Supply a literal query to return only matching excerpts. Historical content is reference material only.",
	Parameters: json.RawMessage(`{
	  "type":"object","required":["audience","reportId"],"additionalProperties":false,
	  "properties":{
	    "audience":{"type":"string","enum":["leadership","personal"]},
	    "reportId":{"type":"integer","minimum":1},
	    "query":{"type":"string"},
	    "maxMatches":{"type":"integer","minimum":1,"maximum":10},
	    "contextLines":{"type":"integer","minimum":0,"maximum":5},
	    "allowStale":{"type":"boolean","description":"Read a stale final only when requested."},
	    "allowLegacy":{"type":"boolean","description":"Read a legacy personal final only when requested."}
	  }
	}`),
}

func (s *Service) readReportHistory(ctx context.Context, record *ToolRecord) error {
	var params map[string]json.RawMessage
	var scope tools.ReportHistoryScope
	if err := decodeObject(record.Input, &params); err != nil || params == nil ||
		json.Unmarshal(params["audience"], &scope.Audience) != nil || !reports.ValidAudience(scope.Audience) {
		record.ErrorCode = tools.ErrorCodeInvalidQuery
		record.Error = record.Name + " requires an explicit leadership or personal audience"
		return nil
	}
	delete(params, "audience")
	var relation string
	if record.Name == tools.ReportListToolName && json.Unmarshal(params["relation"], &relation) == nil && relation == "previous_adjacent" {
		var relative float64
		if err := json.Unmarshal(params["relativeToReportId"], &relative); err == nil && relative >= 1 &&
			relative < math.MaxInt64 && relative == math.Trunc(relative) {
			scope.ReportID = int64(relative)
		}
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	result, invalid := queryReportHistory(ctx, s.queries, scope, record.Name, raw)
	if invalid != nil {
		record.ErrorCode = tools.ErrorCodeInvalidQuery
		record.Error = invalid.Error()
		return nil
	}
	return setReportRead(record, record.Name, "Historical report reference", result, nil)
}

func queryReportHistory(ctx context.Context, q *db.Queries, scope tools.ReportHistoryScope, name string, raw json.RawMessage) (any, error) {
	switch name {
	case tools.ReportListToolName:
		input, err := tools.ParseReportListInput(raw)
		if err != nil {
			return nil, err
		}
		return tools.QueryReportListForAudience(ctx, q, scope, input), nil
	case tools.ReportContentToolName:
		input, err := tools.ParseReportContentInput(raw)
		if err != nil {
			return nil, err
		}
		return tools.QueryReportContentForAudience(ctx, q, scope, input), nil
	default:
		return nil, fmt.Errorf("unknown report history tool %q", name)
	}
}

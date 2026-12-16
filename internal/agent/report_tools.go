package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/api/jsstr"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/reports"
	"github.com/dev-zapi/weekly-reporter/internal/wiretime"
)

const reportCreateOperation = "reports.create"

var reportsTool = aiclient.Tool{
	Name:        "reports",
	Description: "Find and manage weekly reports. Use get for one audience, preview for a period, or read_writing_inputs to freeze the exact material for writing. Update, delete and regenerate_source require confirmation. Regeneration refreshes both audience drafts.",
	Parameters: json.RawMessage(`{
	  "type":"object","required":["operation","params"],"additionalProperties":false,
	  "properties":{
	    "operation":{"type":"string","enum":["list","search","get","preview","create","update","delete","regenerate_source","read_writing_inputs"]},
	    "params":{"type":"object","additionalProperties":false,"properties":{
	      "id":{"type":"integer","minimum":1,"description":"The report ID for get, update, delete, regenerate_source or read_writing_inputs."},
	      "audience":{"type":"string","enum":["leadership","personal"],"description":"Required for get, preview, search and read_writing_inputs."},
	      "title":{"type":"string","description":"Report title for create or update."},
	      "weekStart":{"type":"string","description":"Week start with RFC3339 offset for preview or create."},
	      "weekEnd":{"type":"string","description":"Week end with RFC3339 offset for preview or create."},
	      "q":{"type":"string","description":"Optional literal search across the title and selected audience content."},
	      "startDate":{"type":"string","description":"Earliest week start with an RFC3339 offset for search."},
	      "endDate":{"type":"string","description":"Latest week end with an RFC3339 offset for search."},
	      "page":{"type":"integer","minimum":1,"description":"Report list or search page, default 1."},
	      "pageSize":{"type":"integer","minimum":1,"maximum":25,"description":"List or search page size, default 10."},
	      "templateId":{"type":"string","description":"Optional template selection for read_writing_inputs."},
	      "styleKey":{"type":"string","description":"Optional AI writing style override for read_writing_inputs."}
	    }},
	    "reason":{"type":"string","description":"Required for create, update, delete and regenerate_source."}
	  }
	}`),
}

type reportIDParams struct {
	ID int64 `json:"id"`
}
type reportAudienceParams struct {
	reportIDParams
	Audience string `json:"audience"`
}
type reportWeekParams struct {
	WeekStart string `json:"weekStart"`
	WeekEnd   string `json:"weekEnd"`
}
type reportCreateParams struct {
	reportWeekParams
	Title string `json:"title"`
}
type reportUpdateParams struct {
	reportIDParams
	Title string `json:"title"`
}

func (params reportWeekParams) parse() (wiretime.OffsetInstant, wiretime.OffsetInstant, error) {
	start, startOK := wiretime.ParseOffsetInstant(params.WeekStart)
	end, endOK := wiretime.ParseOffsetInstant(params.WeekEnd)
	if !startOK || !endOK || start.Instant.After(end.Instant) {
		return start, end, readInputError("weekStart and weekEnd must be ordered RFC3339 timestamps with explicit offsets")
	}
	return start, end, nil
}

func (s *Service) runReportTool(
	ctx context.Context, prepared PreparedTurn, turn *Turn, record *ToolRecord, input toolInput,
	evidence *ChangeEvidence, save func(*db.Queries) error,
) error {
	operation := "reports." + input.Operation
	switch input.Operation {
	case "list", "search", "get", "preview", "read_writing_inputs":
		if input.Reason != "" {
			record.Error = operation + " accepts only operation and params"
			return nil
		}
		if input.Operation == "read_writing_inputs" {
			return s.readWritingMaterial(ctx, prepared, turn, record, input.Params, save)
		}
		result, err := s.readReport(ctx, input.Operation, input.Params)
		return setReportRead(record, operation, "Weekly reports", result, err)
	case "create":
		return s.appendReport(ctx, prepared, turn, record, input.Params, input.Reason, evidence, save)
	case "update":
		var params reportUpdateParams
		if err := decodeObject(string(input.Params), &params); err != nil ||
			params.ID < 1 || jsstr.Trim(params.Title) == "" || jsstr.UTF16Len(params.Title) > 200 {
			record.Error = "reports.update requires a positive id and a nonblank title of up to 200 characters"
			return nil
		}
		params.Title = jsstr.Trim(params.Title)
		return s.proposeChange(ctx, prepared.sessionID, turn, record, operation, params, input.Reason, evidence, save)
	case "delete", "regenerate_source":
		var params reportIDParams
		if err := decodeObject(string(input.Params), &params); err != nil || params.ID < 1 {
			record.Error = operation + " requires a positive id"
			return nil
		}
		return s.proposeChange(ctx, prepared.sessionID, turn, record, operation, params, input.Reason, evidence, save)
	default:
		record.Error = fmt.Sprintf("unsupported tool operation %q", operation)
		return nil
	}
}

func setReportRead(record *ToolRecord, operation, source string, result any, err error) error {
	if err != nil {
		var invalid readInputError
		switch {
		case errors.Is(err, sql.ErrNoRows), errors.Is(err, reports.ErrReportNotFound), errors.Is(err, reports.ErrVariantNotFound),
			errors.As(err, &invalid):
			record.Error = err.Error()
			return nil
		default:
			return err
		}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if len(raw) > 128_000 {
		record.Error = "The read exceeds the model response budget. Request a smaller page or a narrower range."
		return nil
	}
	record.Receipt = &ReadReceipt{Operation: operation, Source: source, Result: raw, Untrusted: true}
	return nil
}

type reportPageParams struct {
	Page     int64 `json:"page"`
	PageSize int64 `json:"pageSize"`
}

func (params reportPageParams) valid() bool {
	return params.Page > 0 && params.PageSize > 0 && params.PageSize <= 25 && params.Page-1 <= math.MaxInt64/params.PageSize
}

type reportSummary struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	WeekStart string `json:"weekStart"`
	WeekEnd   string `json:"weekEnd"`
}

func summarizeReport(report reports.ReportJSON) reportSummary {
	title, _ := excerpt(report.Title, 300)
	return reportSummary{report.ID, title, report.WeekStart, report.WeekEnd}
}

type reportPage struct {
	Reports []reportSummary `json:"reports"`
	Total   int64           `json:"total"`
	reportPageParams
}

func (s *Service) readReport(ctx context.Context, operation string, raw json.RawMessage) (any, error) {
	defaultPage := reportPageParams{Page: 1, PageSize: 10}
	switch operation {
	case "list":
		params := defaultPage
		if err := decodeObject(string(raw), &params); err != nil || !params.valid() {
			return nil, readInputError("reports.list accepts page and pageSize (1–25)")
		}
		items, count, err := reports.List(ctx, s.queries, params.PageSize, (params.Page-1)*params.PageSize)
		summaries := make([]reportSummary, 0, len(items))
		for _, item := range items {
			summaries = append(summaries, summarizeReport(item.ReportJSON))
		}
		return reportPage{summaries, count, params}, err
	case "search":
		params := struct {
			reportPageParams
			Audience  string `json:"audience"`
			Query     string `json:"q"`
			StartDate string `json:"startDate"`
			EndDate   string `json:"endDate"`
		}{reportPageParams: defaultPage}
		if err := decodeObject(string(raw), &params); err != nil || !params.valid() || !reports.ValidAudience(params.Audience) {
			return nil, readInputError("reports.search requires an audience and accepts q, startDate, endDate, page and pageSize (1–25)")
		}
		start, err := reportDateKey(params.StartDate)
		if err != nil {
			return nil, err
		}
		end, err := reportDateKey(params.EndDate)
		if err != nil {
			return nil, err
		}
		if start != "" && end != "" && start > end {
			return nil, readInputError("startDate cannot be after endDate")
		}
		items, err := reports.Search(ctx, s.queries, params.Query, start, end, params.Audience)
		total := int64(len(items))
		offset := min((params.Page-1)*params.PageSize, total)
		items = items[offset : offset+min(params.PageSize, total-offset)]
		summaries := make([]reportSummary, 0, len(items))
		for _, item := range items {
			summaries = append(summaries, summarizeReport(item.ReportJSON))
		}
		return reportPage{summaries, total, params.reportPageParams}, err
	case "get":
		var params reportAudienceParams
		if err := decodeObject(string(raw), &params); err != nil || params.ID < 1 || !reports.ValidAudience(params.Audience) {
			return nil, readInputError("reports.get requires a positive id and an explicit leadership or personal audience")
		}
		bundle, err := reports.GetReportBundle(ctx, s.queries, params.ID)
		if err != nil {
			return nil, err
		}
		if bundle == nil {
			return nil, reports.ErrReportNotFound
		}
		for _, variant := range bundle.Variants {
			if variant.Variant == params.Audience {
				return reportDetail(bundle.Report, variant), nil
			}
		}
		if params.Audience == "personal" && (len(bundle.Variants) == 0 || bundle.Report.LegacyFinalRevision > 0) {
			return reportDetail(bundle.Report, reports.LegacyVariant(bundle.Report)), nil
		}
		return nil, reports.ErrVariantNotFound
	case "preview":
		var params struct {
			reportWeekParams
			Audience string `json:"audience"`
		}
		if err := decodeObject(string(raw), &params); err != nil || !reports.ValidAudience(params.Audience) {
			return nil, readInputError("reports.preview requires weekStart, weekEnd and a leadership or personal audience")
		}
		start, end, err := params.parse()
		if err != nil {
			return nil, err
		}
		variants, err := reports.PreviewReportSourceDrafts(ctx, s.queries, start.Key, end.Key, start.Location, end.Location)
		if err != nil {
			return nil, err
		}
		for _, variant := range variants {
			if variant.Variant == params.Audience {
				return variant, nil
			}
		}
		return nil, reports.ErrVariantNotFound
	default:
		return nil, readInputError("unsupported report read")
	}
}

func reportDetail(report reports.ReportJSON, variant reports.VariantJSON) any {
	return struct {
		Report  reportSummary       `json:"report"`
		Variant reports.VariantJSON `json:"variant"`
	}{summarizeReport(report), variant}
}

func reportDateKey(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	parsed, ok := wiretime.ParseOffsetInstant(raw)
	if !ok {
		return "", readInputError(wiretime.DateFilterFormatMessage)
	}
	return parsed.Key, nil
}

func (s *Service) appendReport(
	ctx context.Context, prepared PreparedTurn, turn *Turn, record *ToolRecord, raw json.RawMessage,
	reason string, evidence *ChangeEvidence, save func(*db.Queries) error,
) error {
	var params reportCreateParams
	reason = strings.TrimSpace(reason)
	if err := decodeObject(string(raw), &params); err != nil || jsstr.Trim(params.Title) == "" ||
		jsstr.UTF16Len(params.Title) > 200 || reason == "" || len(reason) > 2000 {
		record.Error = "reports.create requires a nonblank title of up to 200 characters, weekStart, weekEnd, and a reason"
		return nil
	}
	start, end, err := params.parse()
	if err != nil {
		record.Error = err.Error()
		return nil
	}
	params.Title = jsstr.Trim(params.Title)
	windowStart, windowEnd := reports.ParseWeekBounds(start.Key, end.Key, start.Location, end.Location)
	canonical, _ := json.Marshal(struct {
		Title     string
		WeekStart string
		WeekEnd   string
		Start     reports.WeekBounds
		End       reports.WeekBounds
	}{params.Title, start.Key, end.Key, windowStart, windowEnd})
	key := appendKey(turn.ID, reportCreateOperation, canonical)
	message := strings.Join(strings.Fields(turn.Message), " ")
	// Anything derived from earlier reads needs review unless the user message supplies the full write arguments.
	if evidence != nil && !(strings.Contains(message, strings.Join(strings.Fields(params.Title), " ")) &&
		strings.Contains(message, params.WeekStart) && strings.Contains(message, params.WeekEnd)) {
		if found, err := s.reuseAppend(ctx, record, key, save); found || err != nil {
			return err
		}
		return s.proposeChange(ctx, prepared.sessionID, turn, record, reportCreateOperation, params, reason, evidence, save)
	}
	now := s.now()
	return s.executeAppend(ctx, prepared.sessionID, record, key, reason, now, save, func(tx *db.Queries) (int64, any, error) {
		created, err := createReport(ctx, tx, params.Title, start, end, now.Unix())
		if err != nil {
			return 0, nil, err
		}
		result, err := reportAppendResult(created)
		return created.Report.ID, result, err
	})
}

func createReport(ctx context.Context, tx *db.Queries, title string, start, end wiretime.OffsetInstant, now int64) (reports.CreatedReport, error) {
	return reports.CreateReportWithSourceDrafts(ctx, tx, reports.CreateReportInput{
		Title: title, WeekStart: start.Key, WeekEnd: end.Key, StartLocation: start.Location, EndLocation: end.Location,
	}, now)
}

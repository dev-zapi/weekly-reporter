package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"time"
	_ "time/tzdata"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/api/events"
	"github.com/dev-zapi/weekly-reporter/internal/periods"
	"github.com/dev-zapi/weekly-reporter/internal/wiretime"
)

const dateLayout = "2006-01-02"

var eventTool = aiclient.Tool{
	Name: "events",
	Description: "Read timeline events, heatmap or references. Create a manual event, or propose an event edit or deletion. " +
		"Use relativeRange for relative calendar queries. " +
		"Pass the returned nextCursor with the same filters to continue paging.",
	Parameters: json.RawMessage(`{
	  "type":"object","additionalProperties":false,"required":["operation","params"],
	  "properties":{
	    "operation":{"type":"string","enum":["list","get","heatmap","references","create","update","delete"]},
	    "reason":{"type":"string","description":"Required for create, update and delete. State why the user requests the change."},
	    "params":{"type":"object","additionalProperties":false,"properties":{
	      "content":{"type":"string","description":"Event text for create or update. Preserve #tags, @event and %plan item references exactly."},
	      "eventTime":{"type":"string","description":"Work time for create or update. RFC3339 with offset. Omit to record it at the current time."},
	      "id":{"type":"integer","minimum":1,"description":"Event ID for get, references, update or delete."},
	      "days":{"type":"integer","minimum":1,"maximum":365,"description":"Lookback for heatmap, default 30. Uses the browser timezone."},
	      "isImportant":{"type":"boolean","description":"New importance flag for update."},
	      "relativeRange":{"type":"string","enum":["today","yesterday","this_week","last_week","next_week"],
	        "description":"The server resolves the range in the browser timezone. Do not combine with explicit dates."},
	      "date":{"type":"string","description":"Single calendar day as an RFC3339 instant with offset, e.g. 2026-11-03T00:00:00+08:00."},
	      "startDate":{"type":"string","description":"First calendar day as an RFC3339 instant with offset. Supply with endDate."},
	      "endDate":{"type":"string","description":"Last calendar day, inclusive, as an RFC3339 instant with offset."},
	      "source":{"type":"string","enum":["manual","auto"]},
	      "limit":{"type":"integer","minimum":1,"maximum":25,"description":"Page size, default 10."},
	      "offset":{"type":"integer","minimum":0,"description":"For references, pass nextOffset to continue."},
	      "cursor":{"type":"object","additionalProperties":false,"required":["id","eventTime"],"properties":{
	        "id":{"type":"integer","minimum":1},"eventTime":{"type":"integer","description":"Unix milliseconds from nextCursor."}
	      }}
	    }}
	  }
	}`),
}

type timelineParams struct {
	RelativeRange string `json:"relativeRange"`
	Date          string `json:"date"`
	StartDate     string `json:"startDate"`
	EndDate       string `json:"endDate"`
	Source        string `json:"source"`
	Limit         *int64 `json:"limit"`
	Cursor        *struct {
		ID        int64  `json:"id"`
		EventTime *int64 `json:"eventTime"`
	} `json:"cursor"`
}

type TimelineQuery struct {
	StartDate     string         `json:"startDate"`
	EndDate       string         `json:"endDate"`
	WindowStart   time.Time      `json:"windowStart"`
	WindowEnd     time.Time      `json:"windowEndExclusive"`
	TimeZone      string         `json:"timeZone"`
	RelativeRange string         `json:"relativeRange,omitempty"`
	Source        string         `json:"source,omitempty"`
	Limit         int64          `json:"limit"`
	Cursor        *events.Cursor `json:"cursor,omitempty"`
}

type TimelineEvent struct {
	ID        int64  `json:"id"`
	EventTime string `json:"eventTime"`
	Source    string `json:"source"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated,omitempty"`
}

type ReadReceipt struct {
	Operation  string          `json:"operation"`
	Source     string          `json:"source"`
	Query      *TimelineQuery  `json:"query,omitempty"`
	Events     []TimelineEvent `json:"events"`
	NextCursor *events.Cursor  `json:"nextCursor"`
	HasMore    bool            `json:"hasMore"`
	Result     json.RawMessage `json:"result,omitempty"`
	Untrusted  bool            `json:"untrusted,omitempty"`
}

func (s *Service) readTimeline(ctx context.Context, raw json.RawMessage, requestTime time.Time) (*ReadReceipt, error) {
	var params *timelineParams
	if err := decodeObject(string(raw), &params); err != nil {
		return nil, fmt.Errorf("invalid events.list parameters: %w", err)
	}
	if params == nil {
		return nil, errors.New("events.list requires a params object")
	}
	query, err := resolveTimelineQuery(*params, requestTime)
	if err != nil {
		return nil, err
	}
	filter := events.ListQuery{
		Range:  &events.Window{Start: query.WindowStart, End: query.WindowEnd},
		Limit:  strconv.FormatInt(query.Limit, 10),
		Source: query.Source,
	}
	if query.Cursor != nil {
		filter.CursorID = strconv.FormatInt(query.Cursor.ID, 10)
		filter.CursorTime = strconv.FormatInt(query.Cursor.EventTime, 10)
	}
	page, err := events.List(ctx, s.queries, filter)
	if err != nil {
		log.Printf("Agent timeline read failed: %v", err)
		return nil, errors.New("failed to read the timeline")
	}
	receipt := &ReadReceipt{
		Operation: "events.list", Source: "Timeline", Query: &query,
		Events: make([]TimelineEvent, 0, len(page.Events)), NextCursor: page.NextCursor, HasMore: page.HasMore,
	}
	for _, event := range page.Events {
		content, truncated := excerpt(event.Content, 800)
		receipt.Events = append(receipt.Events, TimelineEvent{
			ID: event.ID, EventTime: event.EventTime, Source: event.Source, Content: content, Truncated: truncated,
		})
	}
	return receipt, nil
}

func resolveTimelineQuery(params timelineParams, requestTime time.Time) (TimelineQuery, error) {
	query := TimelineQuery{TimeZone: requestTime.Location().String(), RelativeRange: params.RelativeRange, Source: params.Source, Limit: 10}
	if params.Limit != nil {
		query.Limit = *params.Limit
	}
	if query.Limit < 1 || query.Limit > 25 {
		return query, errors.New("limit must be between 1 and 25")
	}
	if query.Source != "" && query.Source != "manual" && query.Source != "auto" {
		return query, errors.New("source must be manual or auto")
	}
	if params.Cursor != nil {
		if params.Cursor.ID < 1 || params.Cursor.EventTime == nil {
			return query, errors.New("cursor requires a positive id and an eventTime in Unix milliseconds")
		}
		query.Cursor = &events.Cursor{ID: params.Cursor.ID, EventTime: *params.Cursor.EventTime}
	}

	hasDates := params.Date != "" || params.StartDate != "" || params.EndDate != ""
	loc := requestTime.Location()
	var start, end time.Time
	switch {
	case params.RelativeRange != "":
		if hasDates {
			return query, errors.New("use relativeRange or explicit dates")
		}
		switch params.RelativeRange {
		case "today", "yesterday":
			start = requestTime
			if params.RelativeRange == "yesterday" {
				start = start.AddDate(0, 0, -1)
			}
			end = start
		case "this_week", "last_week", "next_week":
			reference := requestTime
			if params.RelativeRange == "last_week" {
				reference = reference.AddDate(0, 0, -7)
			}
			if params.RelativeRange == "next_week" {
				reference = reference.AddDate(0, 0, 7)
			}
			query.StartDate, query.EndDate = periods.WeekRange(reference)
			boundsStart := periods.EventWindowStart(query.StartDate, query.EndDate)
			start, _ = time.ParseInLocation(dateLayout, boundsStart, loc)
			end, _ = time.ParseInLocation(dateLayout, query.EndDate, loc)
		default:
			return query, errors.New("unknown relativeRange")
		}
	case params.Date != "" && params.StartDate == "" && params.EndDate == "":
		var err error
		start, err = timelineDate("date", params.Date, loc)
		if err != nil {
			return query, err
		}
		end = start
	case params.Date == "" && params.StartDate != "" && params.EndDate != "":
		var err error
		start, err = timelineDate("startDate", params.StartDate, loc)
		if err != nil {
			return query, err
		}
		end, err = timelineDate("endDate", params.EndDate, loc)
		if err != nil {
			return query, err
		}
		if start.After(end) {
			return query, errors.New("startDate must be on or before endDate")
		}
	default:
		return query, errors.New("specify date, startDate and endDate, or relativeRange")
	}
	if query.StartDate == "" {
		query.StartDate, query.EndDate = start.Format(dateLayout), end.Format(dateLayout)
	}
	query.WindowStart, _ = events.CalendarDayWindow(start)
	_, query.WindowEnd = events.CalendarDayWindow(end)
	return query, nil
}

func timelineDate(field, value string, location *time.Location) (time.Time, error) {
	parsed, ok := wiretime.ParseOffsetInstant(value)
	if !ok {
		return time.Time{}, fmt.Errorf("%s %s", field, wiretime.DateFilterFormatMessage)
	}
	// Interpret the supplied calendar label in the browser's named zone so
	// the two ends of a range can carry different daylight-saving offsets.
	return time.ParseInLocation(dateLayout, parsed.Key, location)
}

func excerpt(text string, limit int) (string, bool) {
	for index := range text {
		if limit == 0 {
			return text[:index], true
		}
		limit--
	}
	return text, false
}

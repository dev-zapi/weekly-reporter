package agent

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"

	"github.com/dev-zapi/weekly-reporter/internal/api/events"
	"github.com/dev-zapi/weekly-reporter/internal/api/events/heatmap"
	"github.com/dev-zapi/weekly-reporter/internal/api/events/references"
	"github.com/dev-zapi/weekly-reporter/internal/api/tags"
)

type readInputError string

func (e readInputError) Error() string { return string(e) }

func (s *Service) readTool(ctx context.Context, prepared PreparedTurn, operation string, raw json.RawMessage) (*ReadReceipt, error) {
	source := "Timeline"
	untrusted := true
	var result any
	var err error
	switch operation {
	case "events.list":
		return s.readTimeline(ctx, raw, prepared.requestTime)
	case "events.get":
		result, err = s.readEvent(ctx, raw)
	case "events.heatmap":
		untrusted = false
		result, err = s.readHeatmap(ctx, prepared, raw)
	case "events.references":
		result, err = s.readEventReferences(ctx, raw)
	case "tags.list":
		result, err = s.readTags(ctx, raw)
	case "collect_sources.list", "collect_sources.get":
		source = "Collection sources"
		result, err = s.readCollectSources(ctx, operation, raw)
	case "templates.list":
		source = "Weekly report templates"
		result, err = readTemplateTool(ctx, s.queries, "list", raw)
	case "templates.get":
		source = "Weekly report templates"
		result, err = readTemplateTool(ctx, s.queries, "get", raw)
	case "ai_styles.list":
		source = "AI writing styles"
		result, err = readStyleTool(ctx, s.queries, "list", raw)
	case "ai_styles.get":
		source = "AI writing styles"
		result, err = readStyleTool(ctx, s.queries, "get", raw)
	case "agent_sessions.list", "agent_sessions.get":
		source = "Agent session headers"
		result, err = s.readAgentSessions(ctx, prepared.sessionID, operation, raw)
	case "pending_changes.list":
		source = "Agent session"
		untrusted = false
		result, err = s.readPendingList(ctx, prepared.sessionID, raw)
	case "pending_changes.get":
		source = "Agent session"
		result, err = s.readPendingChange(ctx, prepared.sessionID, raw)
	}
	var invalid readInputError
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.As(err, &invalid):
		return nil, err
	case err != nil:
		log.Printf("Agent %s failed: %v", operation, err)
		return nil, errors.New("Could not read " + operation)
	}
	packed, err := json.Marshal(result)
	if err != nil {
		return nil, errors.New("Could not encode " + operation)
	}
	if len(packed) > 20_000 {
		return nil, errors.New("The read exceeds the model response budget. Request a smaller page.")
	}
	return &ReadReceipt{Operation: operation, Source: source, Result: packed, Untrusted: untrusted}, nil
}

func (s *Service) readEvent(ctx context.Context, raw json.RawMessage) (any, error) {
	var params eventIDParams
	if err := decodeObject(string(raw), &params); err != nil || params.ID < 1 {
		return nil, readInputError("events.get requires a positive id")
	}
	event, err := events.Get(ctx, s.queries, params.ID)
	if err != nil {
		return nil, err
	}
	content, truncated := excerpt(event.Content, 3000)
	event.Content = content
	metadataTruncated := len(event.Metadata) > 2000
	if metadataTruncated {
		event.Metadata = nil
	}
	return struct {
		events.EventDetail
		Truncated         bool `json:"truncated,omitempty"`
		MetadataTruncated bool `json:"metadataTruncated,omitempty"`
	}{event, truncated, metadataTruncated}, nil
}

func (s *Service) readHeatmap(ctx context.Context, prepared PreparedTurn, raw json.RawMessage) (any, error) {
	params := struct {
		Days int64 `json:"days"`
	}{Days: 30}
	if err := decodeObject(string(raw), &params); err != nil || params.Days < 1 || params.Days > 365 {
		return nil, readInputError("events.heatmap expects days between 1 and 365")
	}
	location := prepared.requestTime.Location()
	data, err := heatmap.Get(ctx, s.queries, prepared.requestTime, params.Days, location)
	return struct {
		Data     []heatmap.Day `json:"data"`
		Days     int64         `json:"days"`
		TimeZone string        `json:"timeZone"`
	}{data, params.Days, location.String()}, err
}

func (s *Service) readEventReferences(ctx context.Context, raw json.RawMessage) (any, error) {
	params := struct {
		eventIDParams
		Limit  int `json:"limit"`
		Offset int `json:"offset"`
	}{Limit: 10}
	if err := decodeObject(string(raw), &params); err != nil || params.ID < 1 || params.Limit < 1 ||
		params.Limit > 25 || params.Offset < 0 {
		return nil, readInputError("events.references requires a positive id, limit between 1 and 25, and a nonnegative offset")
	}
	result, err := references.Get(ctx, s.queries, params.ID)
	if err != nil {
		return nil, err
	}
	offset, limit := params.Offset, params.Limit
	count := len(result.Referrers)
	maxCount := max(count, result.CommentReferrers.Count, result.AnnotationReferrers.Count)
	var next *int
	if offset < maxCount-limit {
		next = ptr(offset + limit)
	}
	// Sorting by stable identifiers makes the offset usable across reads.
	slices.SortFunc(result.Referrers, func(a, b references.EventReferrer) int {
		return cmp.Compare(a.ID, b.ID)
	})
	result.Referrers = readPage(result.Referrers, offset, limit)
	for i := range result.Referrers {
		item := &result.Referrers[i]
		item.Content, item.Truncated = excerpt(item.Content, 300)
	}
	result.CommentReferrers.Comments = readPage(result.CommentReferrers.Comments, offset, limit)
	result.AnnotationReferrers.Annotations = readPage(result.AnnotationReferrers.Annotations, offset, limit)
	return struct {
		references.EventReferences
		EventID       int64 `json:"eventId"`
		ReferrerCount int   `json:"referrerCount"`
		NextOffset    *int  `json:"nextOffset,omitempty"`
	}{result, params.ID, count, next}, nil
}

func readPage[T any](items []T, offset, limit int) []T {
	start := min(offset, len(items))
	return items[start : start+min(limit, len(items)-start)]
}

func (s *Service) readTags(ctx context.Context, raw json.RawMessage) (any, error) {
	params := struct {
		After string `json:"after"`
		Limit int    `json:"limit"`
	}{Limit: 10}
	if err := decodeObject(string(raw), &params); err != nil || params.Limit < 1 || params.Limit > 25 {
		return nil, readInputError("tags.list expects an optional after cursor and limit between 1 and 25")
	}
	all, err := tags.List(ctx, s.queries)
	if err != nil {
		return nil, err
	}
	for len(all) > 0 && all[0].Name <= params.After {
		all = all[1:]
	}
	var next string
	if len(all) > params.Limit {
		all = all[:params.Limit]
		next = all[len(all)-1].Name
	}
	return struct {
		Tags      []tags.TagCount `json:"tags"`
		NextAfter string          `json:"nextAfter,omitempty"`
	}{all, next}, nil
}

func (s *Service) readPendingList(ctx context.Context, sessionID int64, raw json.RawMessage) (any, error) {
	var params struct {
		Status string `json:"status"`
		Before int64  `json:"before"`
	}
	if err := decodeObject(string(raw), &params); err != nil || params.Before < 0 || !validPendingStatus(params.Status, false) {
		return nil, readInputError("pending_changes.list expects an optional before cursor and status pending, confirmed or discarded")
	}
	page, err := s.PendingChanges(ctx, sessionID, params.Before, params.Status)
	if err != nil {
		return nil, err
	}
	changes := make([]PendingChangeRef, 0, len(page.Changes))
	for _, change := range page.Changes {
		changes = append(changes, PendingChangeRef{
			ID: change.ID, Operation: change.Operation, Target: change.Target, Version: change.Version, Status: change.Status,
		})
	}
	return struct {
		Changes []PendingChangeRef `json:"changes"`
		Before  *int64             `json:"before,omitempty"`
	}{changes, page.Before}, nil
}

func (s *Service) readPendingChange(ctx context.Context, sessionID int64, raw json.RawMessage) (any, error) {
	var params eventIDParams
	if err := decodeObject(string(raw), &params); err != nil || params.ID < 1 {
		return nil, readInputError("pending_changes.get requires a positive id")
	}
	change, err := s.PendingChange(ctx, sessionID, params.ID)
	if err != nil {
		return nil, err
	}
	var diff []ChangeDiff
	if err := json.Unmarshal(change.Diff, &diff); err != nil {
		return nil, fmt.Errorf("unusable change diff: %w", err)
	}
	count := len(diff)
	diff = diff[:min(count, 6)]
	for i := range diff {
		diff[i].Before = boundedValue(diff[i].Before)
		diff[i].After = boundedValue(diff[i].After)
	}
	change.Diff, err = json.Marshal(diff)
	if err != nil {
		return nil, err
	}
	if len(change.Result) > 2000 {
		change.Result, err = json.Marshal(boundedValue(string(change.Result)))
		if err != nil {
			return nil, err
		}
	}
	return struct {
		PendingChange
		DiffCount int `json:"diffCount"`
	}{change, count}, nil
}

func boundedValue(value any) any {
	text, ok := value.(string)
	if !ok {
		return value
	}
	if clipped, truncated := excerpt(text, 300); truncated {
		return clipped + "…"
	}
	return value
}

func validPendingStatus(status string, allowResolved bool) bool {
	return status == "" || status == "pending" || status == "confirmed" ||
		status == "discarded" || (allowResolved && status == "resolved")
}

func (s *Service) readAgentSessions(ctx context.Context, sessionID int64, operation string, raw json.RawMessage) (any, error) {
	if operation == "agent_sessions.list" {
		var params struct {
			Before   *int64 `json:"before"`
			Archived bool   `json:"archived"`
		}
		if err := decodeObject(string(raw), &params); err != nil || (params.Before != nil && *params.Before < 1) {
			return nil, readInputError("agent_sessions.list accepts a positive before cursor and an optional archived filter")
		}
		var before int64
		if params.Before != nil {
			before = *params.Before
		}
		return s.Sessions(ctx, before, params.Archived)
	}

	var params struct {
		ID *int64 `json:"id"`
	}
	if err := decodeObject(string(raw), &params); err != nil || (params.ID != nil && *params.ID < 1) {
		return nil, readInputError("agent_sessions.get accepts a positive session id")
	}
	if params.ID != nil && *params.ID != sessionID {
		return nil, sql.ErrNoRows
	}
	row, err := s.queries.GetAgentSession(ctx, sessionID)
	return sessionFromRow(row), err
}

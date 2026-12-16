package events

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"net/http"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/api/jsparse"
	"github.com/dev-zapi/weekly-reporter/internal/api/jsstr"
	"github.com/dev-zapi/weekly-reporter/internal/api/respond"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/periods"
	"github.com/dev-zapi/weekly-reporter/internal/wiretime"
)

type ListQuery struct {
	Range                *Window
	Date                 *time.Time
	Source, Tags         string
	Limit                string
	CursorID, CursorTime string
}

// Window is a half-open interval for work time.
type Window struct {
	Start, End time.Time
}

type Cursor struct {
	ID        int64 `json:"id"`
	EventTime int64 `json:"eventTime"`
}

func listHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		input := ListQuery{
			Source: query.Get("source"), Tags: query.Get("tags"), Limit: query.Get("limit"),
			CursorID: query.Get("cursorId"), CursorTime: query.Get("cursorTime"),
		}
		var weekStart, weekEnd *time.Time
		for _, field := range []struct {
			name, code string
			value      **time.Time
		}{
			{"weekStart", "INVALID_WEEK_START", &weekStart},
			{"weekEnd", "INVALID_WEEK_END", &weekEnd},
			{"date", "INVALID_DATE", &input.Date},
		} {
			if raw := query.Get(field.name); raw != "" {
				parsed, ok := wiretime.ParseOffsetInstant(raw)
				if !ok {
					wiretime.InvalidInstantParam(w, field.name, field.code)
					return
				}
				instant := parsed.Instant.In(parsed.Location)
				*field.value = &instant
			}
		}
		if weekStart != nil && weekEnd != nil {
			const dateLayout = "2006-01-02"
			start := periods.EventWindowStart(weekStart.Format(dateLayout), weekEnd.Format(dateLayout))
			rangeStart, _ := time.ParseInLocation(dateLayout, start, weekStart.Location())
			_, rangeEnd := CalendarDayWindow(*weekEnd)
			input.Range = &Window{Start: rangeStart, End: rangeEnd}
		}
		page, err := List(r.Context(), deps.Queries, input)
		if err != nil {
			log.Printf("Error fetching events: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to fetch events", "FETCH_ERROR")
			return
		}
		respond.JSON(w, http.StatusOK, page)
	}
}

// List serves the timeline and the system Agent with the same event filters,
// source aliases and cursor ordering.
func List(ctx context.Context, queries *db.Queries, query ListQuery) (ListPage, error) {
	limit, limitOK := parseLimit(query.Limit)
	filterTags := parseFilterTags(query.Tags)
	// 六个 flag 是 sqlc 的 interface{}（`?N = 0` 的命名参数）。必须显式给
	// int64(0) 而不是留 nil：NULL = 0 在 SQLite 里是 NULL（假），整条 WHERE 会失效。
	params := db.ListEventsParams{
		WeekFilter:     int64(0),
		WeekStart:      0,
		WeekEnd:        0,
		DateFilter:     int64(0),
		DateStart:      0,
		DateEnd:        0,
		SourceEqFilter: int64(0),
		SourceEq:       "",
		SourceNeFilter: int64(0),
		SourceNe:       "",
		CursorFilter:   int64(0),
		CursorTimeLt:   0,
		CursorTimeEq:   0,
		CursorIDFilter: int64(0),
		CursorID:       0,
		Limit:          0,
	}
	tagParams := db.EventsByTagsParams{Tags: filterTags}

	// A tag query searches the entire timeline, preserving the existing HTTP behavior.
	if len(filterTags) == 0 {
		if query.Range != nil {
			params.WeekFilter = int64(1)
			params.WeekStart = query.Range.Start.Unix()
			params.WeekEnd = query.Range.End.Unix() - 1
		}
		if query.Date != nil {
			start, end := CalendarDayWindow(*query.Date)
			params.DateFilter = int64(1)
			params.DateStart = start.Unix()
			params.DateEnd = end.Unix() - 1
		}
	}

	var sourceEqFilter, sourceNeFilter int64
	switch query.Source {
	case "manual":
		sourceEqFilter = 1
		params.SourceEqFilter = int64(1)
		params.SourceEq = "manual"
	case "auto":
		sourceNeFilter = 1
		params.SourceNeFilter = int64(1)
		params.SourceNe = "manual"
	}

	var cursorFilter, cursorIDFilter int64

	// 游标：`cursorId !== null && cursorTime !== null`。空串是 falsy → null；
	// 非数字 → NaN（不是 null），条件照加，只是比较恒为假。
	cursorIDRaw := query.CursorID
	cursorTimeRaw := query.CursorTime
	if cursorIDRaw != "" && cursorTimeRaw != "" {
		cursorID, cursorIDOK, _ := jsparse.ParseIntWithOverflow(cursorIDRaw)
		cursorTime, cursorTimeOK, _ := jsparse.ParseIntWithOverflow(cursorTimeRaw)
		cursorFilter = 1
		params.CursorFilter = int64(1)
		if !cursorTimeOK {
			// `event_time < NaN` 与 `event_time = NaN` 恒为假；flag=2 表达同一
			// 语义，剩下的流程（别名读取、分页计算）与其它请求完全一致。
			cursorFilter = 2
			params.CursorFilter = filterAlwaysFalse
		} else {
			// JS 侧是 Math.floor(cursorTime / 1000)，cursorTime 是毫秒。
			cursorSec := floorDivSec(cursorTime)
			params.CursorTimeLt = cursorSec
			params.CursorTimeEq = cursorSec
		}
		if cursorIDOK {
			cursorIDFilter = 1
			params.CursorIDFilter = int64(1)
			params.CursorID = cursorID
		}
	}

	params.Limit = queryLimit(limit, limitOK)

	tagParams.SourceEqFilter = sourceEqFilter
	tagParams.SourceEq = params.SourceEq
	tagParams.SourceNeFilter = sourceNeFilter
	tagParams.SourceNe = params.SourceNe
	tagParams.CursorFilter = cursorFilter
	tagParams.CursorTimeLt = params.CursorTimeLt
	tagParams.CursorTimeEq = params.CursorTimeEq
	tagParams.CursorIDFilter = cursorIDFilter
	tagParams.CursorID = params.CursorID
	tagParams.Limit = params.Limit

	var rows []db.ListEventsRow
	var err error
	if len(filterTags) > 0 {
		rows, err = queries.ListEventsByTags(ctx, tagParams)
	} else {
		rows, err = queries.ListEvents(ctx, params)
	}
	if err != nil {
		return ListPage{}, err
	}

	aliases, err := sourceAliases(ctx, queries)
	if err != nil {
		// route.ts 在同一个 try 里读 collect_sources，失败同样落到 FETCH_ERROR。
		return ListPage{}, err
	}

	events := make([]ListEvent, 0, len(rows))
	for _, row := range rows {
		item, err := toListEventJSON(row, aliases)
		if err != nil {
			return ListPage{}, err
		}
		events = append(events, item)
	}
	return eventPage(events, limit, limitOK), nil
}

// ListEvent 在 eventJSON 之上多带 commentReferrerCount（评论引用数）。
type ListEvent struct {
	eventJSON
	CommentReferrerCount    int64 `json:"commentReferrerCount"`
	AnnotationReferrerCount int64 `json:"annotationReferrerCount,omitempty"`
	// unixEventTime 是 nextCursor 用的秒级原始值（响应里 eventTime 是 ISO 字符串）。
	unixEventTime int64
}

// MarshalJSON 保证键顺序与 drizzle 的 select 投影一致，并让内嵌结构体不塌陷。
func (e ListEvent) MarshalJSON() ([]byte, error) {
	type raw struct {
		ID                      int64           `json:"id"`
		EventTime               string          `json:"eventTime"`
		Source                  string          `json:"source"`
		Content                 string          `json:"content"`
		Metadata                json.RawMessage `json:"metadata"`
		Category                *string         `json:"category"`
		IsImportant             *bool           `json:"isImportant"`
		CreatedAt               string          `json:"createdAt"`
		UpdatedAt               string          `json:"updatedAt"`
		CommentReferrerCount    int64           `json:"commentReferrerCount"`
		AnnotationReferrerCount int64           `json:"annotationReferrerCount,omitempty"`
	}
	return json.Marshal(raw{
		ID:                      e.ID,
		EventTime:               e.EventTime,
		Source:                  e.Source,
		Content:                 e.Content,
		Metadata:                e.Metadata,
		Category:                e.Category,
		IsImportant:             e.IsImportant,
		CreatedAt:               e.CreatedAt,
		UpdatedAt:               e.UpdatedAt,
		CommentReferrerCount:    e.CommentReferrerCount,
		AnnotationReferrerCount: e.AnnotationReferrerCount,
	})
}

func toListEventJSON(row db.ListEventsRow, aliases map[int64]json.RawMessage) (ListEvent, error) {
	event := ListEvent{
		eventJSON: eventJSON{
			ID:          row.ID,
			EventTime:   isoFromUnix(row.EventTime),
			Source:      row.Source,
			Content:     row.Content,
			Category:    row.Category,
			IsImportant: boolFromColumn(row.IsImportant),
			CreatedAt:   isoFromUnix(row.CreatedAt),
			UpdatedAt:   isoFromUnix(row.UpdatedAt),
		},
		CommentReferrerCount:    row.CommentReferrerCount,
		AnnotationReferrerCount: row.AnnotationReferrerCount,
		unixEventTime:           row.EventTime,
	}
	metadata, err := metadataFromColumn(row.Metadata)
	if err != nil {
		return event, err
	}
	event.Metadata = mergeAliases(metadata, aliases)
	return event, nil
}

// mergeAliases 复刻 `{...event.metadata, aliases}`：metadata 为 null 时摊平成 {}，
// aliases 由 metadata.sourceId 决定（查不到就是空数组）。
func mergeAliases(metadata json.RawMessage, aliases map[int64]json.RawMessage) json.RawMessage {
	fields := map[string]json.RawMessage{}
	if isJSONObject(metadata) {
		if err := json.Unmarshal(metadata, &fields); err != nil {
			fields = map[string]json.RawMessage{}
		}
	}

	var list json.RawMessage = json.RawMessage("[]")
	if rawSourceID, ok := fields["sourceId"]; ok {
		// `sourceId ? map.get(sourceId) || [] : []`：0 是假值，直接走空数组。
		var sourceID int64
		if err := json.Unmarshal(rawSourceID, &sourceID); err == nil && sourceID != 0 {
			if found, ok := aliases[sourceID]; ok {
				list = found
			}
		}
	}
	fields["aliases"] = list

	encoded, err := json.Marshal(fields)
	if err != nil {
		return json.RawMessage("{}")
	}
	return encoded
}

// sourceAliases 读全部 collect_sources 的别名，key 是 source id。
//
// config 是 JSON 文本列（drizzle 的 json mode），`config.aliases || []` 的语义：
// 缺失 / null → 空数组，其它值原样透传（与 TS 的 `as string[] || []` 一致）。
// 非法 JSON 时 drizzle 的 mapFromDriverValue 抛错、整条请求落进 catch，这里一样返回错误。
func sourceAliases(ctx context.Context, q *db.Queries) (map[int64]json.RawMessage, error) {
	rows, err := q.ListCollectSourcesForAliases(ctx)
	if err != nil {
		return nil, err
	}

	aliases := make(map[int64]json.RawMessage, len(rows))
	for _, row := range rows {
		var config map[string]json.RawMessage
		if len(row.Config) > 0 {
			if err := json.Unmarshal(row.Config, &config); err != nil {
				return nil, err
			}
		}
		if raw, ok := config["aliases"]; ok && !isJSONNull(raw) {
			aliases[row.ID] = raw
		} else {
			aliases[row.ID] = json.RawMessage("[]")
		}
	}
	return aliases, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return string(raw) == "null"
}

// ListPage 是 GET 的响应体。
type ListPage struct {
	Events     []ListEvent `json:"events"`
	NextCursor *Cursor     `json:"nextCursor"`
	HasMore    bool        `json:"hasMore"`
}

// eventPage 复刻 GET 尾部的分页计算：
//
//	hasMore = events.length > limit          （NaN limit → false）
//	page    = events.slice(0, limit)         （NaN → 空；负数从尾部扣；越界取全长）
//	nextCursor = page.at(-1) ? {id, eventTime 毫秒} : null
func eventPage(events []ListEvent, limit int64, limitOK bool) ListPage {
	hasMore := false
	var page []ListEvent
	if limitOK {
		hasMore = int64(len(events)) > limit
		page = sliceJS(events, limit)
	} else {
		// limit 是 NaN：slice(0, NaN) 得到空数组，`n > NaN` 恒为 false。
		page = []ListEvent{}
	}
	if page == nil {
		page = []ListEvent{}
	}

	resp := ListPage{Events: page, HasMore: hasMore}
	if len(page) > 0 {
		last := page[len(page)-1]
		cursor := Cursor{ID: last.ID, EventTime: last.unixEventTime * 1000}
		resp.NextCursor = &cursor
	}
	return resp
}

// sliceJS 复刻 `array.slice(0, end)` 的边界规则：NaN → 0、负数 → len+end（不小于 0）、
// 超过长度 → 长度。
func sliceJS(events []ListEvent, end int64) []ListEvent {
	n := int64(len(events))
	if end < 0 {
		end = n + end
		if end < 0 {
			end = 0
		}
	}
	if end > n {
		end = n
	}
	return events[:end]
}

// parseLimit 复刻 `Math.min(parseInt(sp.get('limit') || '50'), 200)`。
// ok=false 表示 parseInt 得到 NaN。空串走默认值（`||` 把空串当假值）。
func parseLimit(raw string) (int64, bool) {
	if raw == "" {
		return 50, true
	}
	n, ok := jsparse.ParseInt(raw)
	if !ok {
		return 0, false
	}
	if n > 200 {
		n = 200
	}
	return n, true
}

// queryLimit 把 JS 的 limit 折成 SQL 的 LIMIT 值。
//
// route.ts 查的是 `limit + 1` 行，然后 slice 掉多余的那行来判 hasMore；drizzle 的
// buildLimit 只在 `limit >= 0` 时才拼子句，所以 limit+1 为负（limit ≤ -2）时整条
// LIMIT 消失。NaN 同理（limitOK=false → 整条 LIMIT 消失）。
func queryLimit(limit int64, limitOK bool) int64 {
	if !limitOK {
		return -1
	}
	next := limit + 1
	if next < 0 {
		return -1
	}
	return next
}

// parseFilterTags 复刻
// `tags.split(',').map(t => t.trim()).filter(t => TAG_CHARSET_REGEX.test(t))`。
func parseFilterTags(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := splitComma(raw)
	tags := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := jsstr.Trim(part)
		if isTagName(trimmed) {
			tags = append(tags, trimmed)
		}
	}
	return tags
}

func splitComma(s string) []string {
	var parts []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ',' {
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return append(parts, s[start:])
}

// CalendarDayWindow uses the calendar of the given instant and returns a
// half-open window. Named browser time zones account for daylight saving.
func CalendarDayWindow(instant time.Time) (start, end time.Time) {
	year, month, day := instant.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, instant.Location()),
		time.Date(year, month, day+1, 0, 0, 0, 0, instant.Location())
}

// floorDivSec 复刻 `Math.floor(ms / 1000)`（drizzle 的 timestamp 映射与游标换算都用它）：
// 负数向 -∞ 取整，与 Go 的整数除法（向零截断）不同。
func floorDivSec(ms int64) int64 {
	return int64(math.Floor(float64(ms) / 1000))
}

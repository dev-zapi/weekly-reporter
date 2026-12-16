// Package events 把事件域路由（`/api/events`、`/api/events/{id}`）挂到 chi 的
// /api 子路由上。行为逐条对照 src/app/api/events 下的 route.ts，服务端逻辑移植自
// src/lib/{tags,references,plan-references}（ADR-0012 / ADR-0016 双存储）。
package events

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/dev-zapi/weekly-reporter/internal/api/jsparse"
	"github.com/dev-zapi/weekly-reporter/internal/api/jsstr"
	"github.com/dev-zapi/weekly-reporter/internal/api/respond"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

// Deps 是本域路由的数据依赖。
type Deps struct {
	Queries *db.Queries
}

// Mount 把事件域注册到 /api 子路由上。
//
// 路由表与 src/app/api/events 目录一一对应：
//
//	GET    /events
//	POST   /events
//	GET    /events/{id}
//	PUT    /events/{id}
//	DELETE /events/{id}
//
// heatmap 与 references 两条更重的查询由同批的另一张票负责，注册在同名前缀下：
// chi 的静态段优先于 {id}，两条路由互不遮蔽。
func Mount(r chi.Router, deps Deps) {
	r.Get("/events", listHandler(deps))
	r.Post("/events", createHandler(deps))
	r.Get("/events/{id}", getHandler(deps))
	r.Put("/events/{id}", updateHandler(deps))
	r.Delete("/events/{id}", deleteHandler(deps))
}

// eventJSON 是 raw_events 行的响应形状：键名与 drizzle 的属性名一致（camelCase），
// 时间列是 Date 经 JSON.stringify 得到的 ISO 字符串，is_important 是 boolean。
type eventJSON struct {
	ID          int64           `json:"id"`
	EventTime   string          `json:"eventTime"`
	Source      string          `json:"source"`
	Content     string          `json:"content"`
	Metadata    json.RawMessage `json:"metadata"`
	Category    *string         `json:"category"`
	IsImportant *bool           `json:"isImportant"`
	CreatedAt   string          `json:"createdAt"`
	UpdatedAt   string          `json:"updatedAt"`
}

// isoFromUnix 复刻 `Date.toISOString()`：UTC、毫秒三位、Z 后缀。
// 数据库存 Unix 秒，所以毫秒位恒为 .000。
func isoFromUnix(sec int64) string {
	return time.Unix(sec, 0).UTC().Format("2006-01-02T15:04:05.000") + "Z"
}

// nullMetadata 是响应里 metadata 为 null 时的字面量。
var nullMetadata = json.RawMessage("null")

// filterAlwaysFalse 是 route.ts 里 NaN 条件的等价物：SQL 的 `flag = 2` 分支
// 让整条谓词恒假，但查询本身照常执行（别名读取与分页计算也不变）。
const filterAlwaysFalse = int64(2)

// metadataFromColumn 把库里的 JSON 文本还原成 JS 侧的值。
//
// drizzle 的 json mode 是 JSON.parse + JSON.stringify，所以：NULL → null；
// 合法 JSON 会按 stringify 的紧凑形式重写；非法 JSON 会让整条查询抛错（route.ts
// 的 catch → 500）。这里用 json.Compact 同时做校验与紧凑化。
func metadataFromColumn(raw []byte) (json.RawMessage, error) {
	if len(raw) == 0 {
		return nullMetadata, nil
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return nil, err
	}
	return json.RawMessage(compact.Bytes()), nil
}

func boolFromColumn(v *int64) *bool {
	if v == nil {
		return nil
	}
	b := *v == 1
	return &b
}

// getHandler 复刻 GET /api/events/{id}：行 + tags 数组（无 tag 时是 []）。
func getHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := jsparse.ParseInt(chi.URLParam(r, "id"))
		if !ok {
			// route.ts 这条分支只回 {error}，没有 code。
			respond.JSON(w, http.StatusBadRequest, respond.ErrorBody{Error: "Invalid event ID"})
			return
		}

		row, err := deps.Queries.GetRawEvent(r.Context(), id)
		if errors.Is(err, sql.ErrNoRows) {
			respond.JSON(w, http.StatusNotFound, respond.ErrorBody{Error: "Event not found"})
			return
		}
		if err != nil {
			log.Printf("Error fetching event: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to fetch event", "FETCH_ERROR")
			return
		}

		tags, err := deps.Queries.ListEventTagNames(r.Context(), id)
		if err != nil {
			log.Printf("Error fetching event: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to fetch event", "FETCH_ERROR")
			return
		}
		metadata, err := metadataFromColumn(row.Metadata)
		if err != nil {
			log.Printf("Error fetching event: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to fetch event", "FETCH_ERROR")
			return
		}

		respond.JSON(w, http.StatusOK, struct {
			ID          int64           `json:"id"`
			EventTime   string          `json:"eventTime"`
			Source      string          `json:"source"`
			Content     string          `json:"content"`
			Metadata    json.RawMessage `json:"metadata"`
			Category    *string         `json:"category"`
			IsImportant *bool           `json:"isImportant"`
			CreatedAt   string          `json:"createdAt"`
			UpdatedAt   string          `json:"updatedAt"`
			Tags        []string        `json:"tags"`
		}{
			ID:          row.ID,
			EventTime:   isoFromUnix(row.EventTime),
			Source:      row.Source,
			Content:     row.Content,
			Metadata:    metadata,
			Category:    row.Category,
			IsImportant: boolFromColumn(row.IsImportant),
			CreatedAt:   isoFromUnix(row.CreatedAt),
			UpdatedAt:   isoFromUnix(row.UpdatedAt),
			Tags:        append([]string{}, tags...),
		})
	}
}

// createHandler 复刻 POST /api/events：内容必填非空白，eventTime 可选；
// 在同一事务里写事件并同步 tags / @引用 / %计划引用。
func createHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := decodeJSON(r)
		if err != nil || rawBody == nil {
			// `const { content, eventTime } = body` 对 null 抛错 → catch。
			log.Printf("Error creating event: unusable request body: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to create event", "CREATE_ERROR")
			return
		}
		// 数组/字符串/数字在 JS 里也能解构（字段全是 undefined），统一折成空字段视图。
		body, _ := objectBody(rawBody)

		content, _ := body["content"].(string)
		if content == "" || jsstr.Trim(content) == "" {
			respond.Error(w, http.StatusBadRequest, "Content is required", "INVALID_CONTENT")
			return
		}

		// route.ts 只取一次 `const now = new Date()`：eventTime 缺省、createdAt、
		// updatedAt 都用同一个时刻，所以这里也只取一次。
		nowMillis := time.Now().UnixMilli()
		eventTimeMillis := nowMillis
		if rawEventTime, hasEventTime := body["eventTime"]; hasEventTime && rawEventTime != nil {
			parsed, ok := coerceDate(rawEventTime)
			if !ok {
				respond.Error(w, http.StatusBadRequest, "Invalid event time", "INVALID_EVENT_TIME")
				return
			}
			// `eventTime ? new Date(eventTime) : now`：校验通过后仍按真值判断，
			// 0 / "" / false 这类假值退回当前时间。
			if truthyJSON(rawEventTime) {
				eventTimeMillis = parsed.Millis
			}
		}

		nowSec := floorDivSec(nowMillis)
		var created db.InsertManualRawEventRow
		err = deps.Queries.InTx(r.Context(), func(tx *db.Queries) error {
			row, err := tx.InsertManualRawEvent(r.Context(), db.InsertManualRawEventParams{
				EventTime: floorDivSec(eventTimeMillis),
				Content:   content,
				CreatedAt: nowSec,
				UpdatedAt: nowSec,
			})
			if err != nil {
				return err
			}
			created = row

			if err := syncEventTags(r.Context(), tx, row.ID, parseTags(content)); err != nil {
				return err
			}
			if err := syncEventReferences(r.Context(), tx, row.ID, ParseReferences(content)); err != nil {
				return err
			}
			return syncEventPlanReferences(r.Context(), tx, row.ID, ParsePlanReferences(content))
		})
		if err != nil {
			log.Printf("Error creating event: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to create event", "CREATE_ERROR")
			return
		}

		metadata, err := metadataFromColumn(created.Metadata)
		if err != nil {
			log.Printf("Error creating event: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to create event", "CREATE_ERROR")
			return
		}
		respond.JSON(w, http.StatusCreated, eventJSON{
			ID:          created.ID,
			EventTime:   isoFromUnix(created.EventTime),
			Source:      created.Source,
			Content:     created.Content,
			Metadata:    metadata,
			Category:    created.Category,
			IsImportant: boolFromColumn(created.IsImportant),
			CreatedAt:   isoFromUnix(created.CreatedAt),
			UpdatedAt:   isoFromUnix(created.UpdatedAt),
		})
	}
}

// updateHandler 复刻 PUT /api/events/{id}。
//
// 逐字移植的判定顺序：存在性 → JSON 解析 → `!body || typeof body !== 'object'`
// → content → eventTime → isImportant。注意 JSON `null` 命中第三条（返回 400
// EMPTY_BODY），而数组能穿过它（数组是 object 且 truthy），最终变成一次「只刷新
// updatedAt」的更新。
func updateHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := jsparse.ParseInt(chi.URLParam(r, "id"))
		if !ok {
			respond.JSON(w, http.StatusBadRequest, respond.ErrorBody{Error: "Invalid event ID"})
			return
		}

		existing, err := deps.Queries.GetRawEvent(r.Context(), id)
		if errors.Is(err, sql.ErrNoRows) {
			respond.JSON(w, http.StatusNotFound, respond.ErrorBody{Error: "Event not found"})
			return
		}
		if err != nil {
			log.Printf("Error updating event: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to update event", "UPDATE_ERROR")
			return
		}

		rawBody, err := decodeJSON(r)
		if err != nil {
			respond.Error(w, http.StatusBadRequest, "Invalid request body", "INVALID_BODY")
			return
		}
		if rawBody == nil {
			// `!body` 对 JSON null 为真（typeof null === 'object'，所以命中这一条）。
			respond.Error(w, http.StatusBadRequest, "Request body cannot be empty", "EMPTY_BODY")
			return
		}
		body, isObject := objectBody(rawBody)
		if !isObject {
			// typeof 不是 object：字符串 / 数字 / 布尔同样命中 EMPTY_BODY。
			respond.Error(w, http.StatusBadRequest, "Request body cannot be empty", "EMPTY_BODY")
			return
		}

		params := db.UpdateRawEventParams{
			Content:     nil,
			EventTime:   nil,
			IsImportant: nil,
			UpdatedAt:   time.Now().Unix(),
			ID:          id,
		}

		contentProvided := false
		contentValue := ""
		if rawContent, present := body["content"]; present {
			content, isString := rawContent.(string)
			if !isString || jsstr.Trim(content) == "" {
				respond.Error(w, http.StatusBadRequest, "Content is required", "INVALID_CONTENT")
				return
			}
			contentProvided = true
			contentValue = content
			params.Content = &contentValue
		}

		if rawEventTime, present := body["eventTime"]; present {
			parsed, ok := coerceDate(rawEventTime)
			if !ok {
				respond.Error(w, http.StatusBadRequest, "Invalid event time", "INVALID_EVENT_TIME")
				return
			}
			sec := floorDivSec(parsed.Millis)
			params.EventTime = &sec
		}

		if rawImportant, present := body["isImportant"]; present {
			important, isBool := rawImportant.(bool)
			if !isBool {
				respond.Error(w, http.StatusBadRequest, "isImportant must be a boolean", "INVALID_IS_IMPORTANT")
				return
			}
			flag := int64(0)
			if important {
				flag = 1
			}
			params.IsImportant = &flag
		}

		var updated db.UpdateRawEventRow
		err = deps.Queries.InTx(r.Context(), func(tx *db.Queries) error {
			row, err := tx.UpdateRawEvent(r.Context(), params)
			if err != nil {
				return err
			}
			updated = row

			// 只有「给了 content」且「事件是手动来源」时才重建三张关联表。
			if !contentProvided || existing.Source != "manual" {
				return nil
			}
			if err := syncEventTags(r.Context(), tx, id, parseTags(contentValue)); err != nil {
				return err
			}
			if err := syncEventReferences(r.Context(), tx, id, ParseReferences(contentValue)); err != nil {
				return err
			}
			return syncEventPlanReferences(r.Context(), tx, id, ParsePlanReferences(contentValue))
		})
		if err != nil {
			log.Printf("Error updating event: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to update event", "UPDATE_ERROR")
			return
		}

		metadata, err := metadataFromColumn(updated.Metadata)
		if err != nil {
			log.Printf("Error updating event: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to update event", "UPDATE_ERROR")
			return
		}
		respond.JSON(w, http.StatusOK, eventJSON{
			ID:          updated.ID,
			EventTime:   isoFromUnix(updated.EventTime),
			Source:      updated.Source,
			Content:     updated.Content,
			Metadata:    metadata,
			Category:    updated.Category,
			IsImportant: boolFromColumn(updated.IsImportant),
			CreatedAt:   isoFromUnix(updated.CreatedAt),
			UpdatedAt:   isoFromUnix(updated.UpdatedAt),
		})
	}
}

// deleteHandler deletes a manual event and its index rows in one transaction.
// Citation text remains in the content that referenced the event.
func deleteHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := jsparse.ParseInt(chi.URLParam(r, "id"))
		if !ok {
			respond.JSON(w, http.StatusBadRequest, respond.ErrorBody{Error: "Invalid event ID"})
			return
		}

		existing, err := deps.Queries.GetRawEvent(r.Context(), id)
		if errors.Is(err, sql.ErrNoRows) {
			respond.JSON(w, http.StatusNotFound, respond.ErrorBody{Error: "Event not found"})
			return
		}
		if err != nil {
			log.Printf("Error deleting event: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to delete event", "DELETE_ERROR")
			return
		}
		if existing.Source != "manual" {
			respond.JSON(w, http.StatusForbidden, respond.ErrorBody{Error: "Cannot delete non-manual event"})
			return
		}

		err = deps.Queries.InTx(r.Context(), func(tx *db.Queries) error {
			if err := tx.DeleteEventTagsByEventID(r.Context(), id); err != nil {
				return err
			}
			if err := tx.DeleteEventReferencesForEvent(r.Context(), id); err != nil {
				return err
			}
			if err := tx.DeleteEventPlanReferencesByEventID(r.Context(), id); err != nil {
				return err
			}
			// 评论文本保留，只清指向本事件的引用索引行（悬挂引用是设计）。
			if err := tx.DeleteCommentReferencesForEvent(r.Context(), id); err != nil {
				return err
			}
			if err := tx.DeleteAnnotationReferencesForEvent(r.Context(), id); err != nil {
				return err
			}
			if err := tx.DeleteAnnotationReplyReferencesForEvent(r.Context(), id); err != nil {
				return err
			}
			return tx.DeleteRawEvent(r.Context(), id)
		})
		if err != nil {
			log.Printf("Error deleting event: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to delete event", "DELETE_ERROR")
			return
		}

		w.WriteHeader(http.StatusNoContent)
	}
}

// syncEventTags 复刻 src/lib/tags/db.ts 的 syncEventTags：先删该事件的关联行，
// 再按解析结果重插（空列表直接返回）。
func syncEventTags(ctx context.Context, tx *db.Queries, eventID int64, tagNames []string) error {
	if err := tx.DeleteEventTagsByEventID(ctx, eventID); err != nil {
		return err
	}
	if len(tagNames) == 0 {
		return nil
	}
	now := time.Now().Unix()
	for _, name := range tagNames {
		if err := tx.InsertEventTag(ctx, db.InsertEventTagParams{
			EventID:   eventID,
			TagName:   name,
			CreatedAt: now,
		}); err != nil {
			return err
		}
	}
	return nil
}

// syncEventReferences 复刻 src/lib/references/db.ts 的 syncEventReferences（ADR-0016）。
func syncEventReferences(ctx context.Context, tx *db.Queries, eventID int64, referencedIDs []int64) error {
	if err := tx.DeleteEventReferencesByEventID(ctx, eventID); err != nil {
		return err
	}
	if len(referencedIDs) == 0 {
		return nil
	}
	now := time.Now().Unix()
	for _, referencedID := range referencedIDs {
		if err := tx.InsertEventReference(ctx, db.InsertEventReferenceParams{
			EventID:           eventID,
			ReferencedEventID: referencedID,
			CreatedAt:         now,
		}); err != nil {
			return err
		}
	}
	return nil
}

// syncEventPlanReferences 复刻 src/lib/plan-references/db.ts 的同名函数。
func syncEventPlanReferences(ctx context.Context, tx *db.Queries, eventID int64, planItemIDs []int64) error {
	if err := tx.DeleteEventPlanReferencesByEventID(ctx, eventID); err != nil {
		return err
	}
	if len(planItemIDs) == 0 {
		return nil
	}
	now := time.Now().Unix()
	for _, planItemID := range planItemIDs {
		if err := tx.InsertEventPlanReference(ctx, db.InsertEventPlanReferenceParams{
			EventID:    eventID,
			PlanItemID: planItemID,
			CreatedAt:  now,
		}); err != nil {
			return err
		}
	}
	return nil
}

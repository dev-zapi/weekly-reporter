package reports

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"math"
	"net/http"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/dev-zapi/weekly-reporter/internal/api/jsjson"
	"github.com/dev-zapi/weekly-reporter/internal/api/jsnum"
	"github.com/dev-zapi/weekly-reporter/internal/api/jsparse"
	"github.com/dev-zapi/weekly-reporter/internal/api/jsstr"
	"github.com/dev-zapi/weekly-reporter/internal/api/respond"
	reportlib "github.com/dev-zapi/weekly-reporter/internal/reports"
	"github.com/dev-zapi/weekly-reporter/internal/wiretime"
)

// 本文件覆盖 /api/reports 的列表、新建、搜索、预览，以及 /api/reports/{id} 的
// 读改删与 regenerate-source。逐条对照 src/app/api/reports 下对应的 route.ts。

// validationsError 是 zod 失败时的 400 形状（details 是序列化后的 ZodError）。
type validationsError struct {
	Error   string          `json:"error"`
	Code    string          `json:"code"`
	Details zodErrorDetails `json:"details"`
}

func respondValidationDetails(w http.ResponseWriter, issues []zodIssue) {
	respond.JSON(w, http.StatusBadRequest, validationsError{
		Error:   "Validation failed",
		Code:    "VALIDATION_ERROR",
		Details: newZodErrorDetails(issues),
	})
}

// parseReportID 复刻 `Number.parseInt(params.id, 10)`；NaN 时 ok=false。
func parseReportID(r *http.Request) (int64, bool) {
	return jsparse.ParseInt10(chi.URLParam(r, "id"))
}

func parseSessionID(r *http.Request) (int64, bool) {
	return jsparse.ParseInt10(chi.URLParam(r, "sessionId"))
}

// ---- GET /api/reports ----

func listReportsHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		page := jsMax(1, parseQueryInt(query.Get("page"), "1"))
		pageSize := jsMax(1, parseQueryInt(query.Get("pageSize"), "10"))
		offset := jsMultiply(page-1, pageSize)

		limitParam, limitOK := bindLimit(pageSize)
		offsetParam, offsetOK := bindOffset(offset)
		if !limitOK || !offsetOK {
			// better-sqlite3 把超出 int64 的 LIMIT/OFFSET 绑成 REAL → datatype
			// mismatch → route.ts 的 catch 是 500 FETCH_ERROR。
			log.Printf("GET /api/reports error: unbindable page=%v pageSize=%v", page, pageSize)
			respond.Error(w, http.StatusInternalServerError, "Failed to fetch reports", "FETCH_ERROR")
			return
		}

		items, total, err := reportlib.List(r.Context(), deps.Queries, limitParam, offsetParam)
		if err != nil {
			log.Printf("GET /api/reports error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to fetch reports", "FETCH_ERROR")
			return
		}

		respond.JSON(w, http.StatusOK, struct {
			Reports  []reportlib.ReportListItem `json:"reports"`
			Total    int64                      `json:"total"`
			Page     any                        `json:"page"`
			PageSize any                        `json:"pageSize"`
		}{
			Reports:  items,
			Total:    total,
			Page:     jsNumberOrNull(page),
			PageSize: jsNumberOrNull(pageSize),
		})
	}
}

// parseQueryInt 复刻 `Number.parseInt(sp.get(x) || fallback, 10)`：空串/缺省走
// fallback；解析失败是 NaN；成功返回 JS 的 double 结果（可能超出 int64）。
func parseQueryInt(raw, fallback string) float64 {
	if raw == "" {
		raw = fallback
	}
	return parseJSIntDouble(raw)
}

// parseJSIntDouble 复刻 `Number.parseInt(s, 10)` 的 double 结果。
//
// 与 jsparse 的差别：radix 固定 10（`0x10` 解析成 0，不是 16），且结果按 double
// 累积——超出 int64 的值保持为 finite double（再大的数字串会到 ±Infinity），
// 绑进 LIMIT/OFFSET 就是 datatype mismatch（500），不能饱和成 MaxInt64。
func parseJSIntDouble(raw string) float64 {
	index := 0
	for index < len(raw) {
		r, size := utf8.DecodeRuneInString(raw[index:])
		if !jsstr.IsSpace(r) {
			break
		}
		index += size
	}

	negative := false
	if index < len(raw) && (raw[index] == '+' || raw[index] == '-') {
		negative = raw[index] == '-'
		index++
	}

	start := index
	for index < len(raw) && raw[index] >= '0' && raw[index] <= '9' {
		index++
	}
	if index == start {
		return math.NaN()
	}

	// parseInt 的规范是先求和再一次性舍入成 double，所以这里把数字前缀交给
	// ParseFloat（同样一次正确舍入），而不是逐位 float 累加。超长数字串得到
	// ±Infinity，与 JS 一致。
	digits := raw[start:index]
	if negative {
		digits = "-" + digits
	}
	value, err := strconv.ParseFloat(digits, 64)
	if err != nil {
		// 只有 ErrRange（溢出成 ±Inf）会走到这里，ParseFloat 仍返回该值。
		if !math.IsInf(value, 0) {
			return math.NaN()
		}
	}
	return value
}

func jsMax(a, b float64) float64 {
	if math.IsNaN(a) || math.IsNaN(b) {
		return math.NaN()
	}
	if a >= b {
		return a
	}
	return b
}

func jsMultiply(a, b float64) float64 { return a * b }

// bindLimit 复刻 drizzle 的 LIMIT 处理（buildLimit）：
//   - NaN → `typeof limit === 'number' && limit >= 0` 为假，子句被丢掉。SQLite 的
//     `LIMIT -1` 是同一语义（无上界）；
//   - 超 int64 的值 → better-sqlite3 把 REAL 绑进 LIMIT → datatype mismatch（500）。
func bindLimit(value float64) (int64, bool) {
	if math.IsNaN(value) {
		return -1, true
	}
	return bindInteger(value)
}

// bindOffset 复刻 drizzle 的 OFFSET 处理：`offset ? sql`offset ${offset}` : void 0`，
// 所以 0 与 NaN 都是「没有 OFFSET 子句」。
func bindOffset(value float64) (int64, bool) {
	if math.IsNaN(value) || value == 0 {
		return 0, true
	}
	return bindInteger(value)
}

func bindInteger(value float64) (int64, bool) {
	if math.IsInf(value, 0) || value != math.Trunc(value) {
		return 0, false
	}
	if value >= 9223372036854775808.0 || value < -9223372036854775808.0 {
		return 0, false
	}
	return int64(value), true
}

// jsNumberOrNull 复刻 JSON.stringify(number)：NaN / ±Infinity 输出 null。
func jsNumberOrNull(value float64) any {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return json.RawMessage("null")
	}
	return json.RawMessage(jsnum.FormatNumber(value))
}

// ---- POST /api/reports ----

func createReportHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := jsjson.DecodeBody(r)
		if err != nil {
			// route.ts 里 request.json() 抛错落进 catch：不是 ZodError → 500。
			log.Printf("POST /api/reports error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to create report", "CREATE_ERROR")
			return
		}

		input, issues := parseCreateReportBody(body)
		if len(issues) > 0 {
			respondValidationDetails(w, issues)
			return
		}

		created, err := reportlib.CreateReportWithSourceDrafts(r.Context(), deps.Queries, reportlib.CreateReportInput{
			Title:         input.Title,
			WeekStart:     input.WeekStart,
			WeekEnd:       input.WeekEnd,
			StartLocation: input.StartLocation,
			EndLocation:   input.EndLocation,
		}, nowUnix())
		if err != nil {
			log.Printf("POST /api/reports error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to create report", "CREATE_ERROR")
			return
		}

		respond.JSON(w, http.StatusCreated, struct {
			Report    reportlib.ReportJSON     `json:"report"`
			Variants  []reportlib.VariantJSON  `json:"variants"`
			Snapshots []reportlib.SnapshotJSON `json:"snapshots"`
		}{Report: created.Report, Variants: created.Variants, Snapshots: created.Snapshots})
	}
}

// ---- POST /api/reports/preview ----

func previewHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := jsjson.DecodeBody(r)
		if err != nil {
			log.Printf("POST /api/reports/preview error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to preview source draft", "PREVIEW_ERROR")
			return
		}

		input, issues := parseReportWeekBody(body)
		if len(issues) > 0 {
			respondValidationDetails(w, issues)
			return
		}

		variants, err := reportlib.PreviewReportSourceDrafts(r.Context(), deps.Queries, input.WeekStart, input.WeekEnd, input.StartLocation, input.EndLocation)
		if err != nil {
			log.Printf("POST /api/reports/preview error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to preview source draft", "PREVIEW_ERROR")
			return
		}
		respond.JSON(w, http.StatusOK, struct {
			Variants []reportlib.PreviewVariant `json:"variants"`
		}{Variants: variants})
	}
}

// ---- GET /api/reports/search ----

// searchDateKey 把一个搜索日期参数折算成 date-only 周期键。
//
// 空串表示未过滤（ok=true）。非空时必须能按请求偏移折出日历日——date-only 与
// naive datetime 都会被 wiretime.ParseOffsetInstant 拒绝，调用方据此回 400。
func searchDateKey(raw string) (key string, ok bool) {
	if raw == "" {
		return "", true
	}
	parsed, ok := wiretime.ParseOffsetInstant(raw)
	if !ok {
		return "", false
	}
	return parsed.Key, true
}

func searchHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		searchQuery := query.Get("q")
		startDate, startOK := searchDateKey(query.Get("startDate"))
		if !startOK {
			// 与 events/plans 同构：日期参数非法一律 {error, code} + 格式示例。
			wiretime.InvalidInstantParam(w, "startDate", "INVALID_START_DATE")
			return
		}
		endDate, endOK := searchDateKey(query.Get("endDate"))
		if !endOK {
			wiretime.InvalidInstantParam(w, "endDate", "INVALID_END_DATE")
			return
		}

		results, err := reportlib.Search(r.Context(), deps.Queries, searchQuery, startDate, endDate, "")
		if err != nil {
			log.Printf("GET /api/reports/search error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Search failed", "SEARCH_ERROR")
			return
		}

		respond.JSON(w, http.StatusOK, struct {
			Reports []reportlib.SearchResultItem `json:"reports"`
		}{Reports: results})
	}
}

// ---- GET /api/reports/{id} ----

func getReportHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reportID, ok := parseReportID(r)
		if !ok {
			respond.Error(w, http.StatusBadRequest, "Invalid report ID", "INVALID_ID")
			return
		}

		bundle, err := reportlib.GetReportBundle(r.Context(), deps.Queries, reportID)
		if err != nil {
			log.Printf("GET /api/reports/[id] error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to fetch report", "FETCH_ERROR")
			return
		}
		if bundle == nil {
			respond.Error(w, http.StatusNotFound, "Report not found", "NOT_FOUND")
			return
		}

		variants := bundle.Variants
		if len(variants) == 0 || (bundle.Report.LegacyFinalRevision > 0 && findVariantJSON(variants, "personal") == nil) {
			variants = append(variants, reportlib.LegacyVariant(bundle.Report))
		}
		content := bundle.Report.Content
		for _, variant := range variants {
			if variant.Variant != "personal" {
				continue
			}
			if variant.FinalContent != nil {
				content = *variant.FinalContent
			} else {
				content = variant.SourceDraft
			}
			break
		}

		response := bundleFrom(bundle)
		// route.ts 在变体表为空时用伪造的个人版变体替换 variants。
		response.Variants = variants
		respond.JSON(w, http.StatusOK, struct {
			reportBundleJSON
			Content string `json:"content"`
		}{reportBundleJSON: response, Content: content})
	}
}

// ---- PUT /api/reports/{id} ----

func updateReportHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reportID, ok := parseReportID(r)
		if !ok {
			respond.Error(w, http.StatusBadRequest, "Invalid report ID", "INVALID_ID")
			return
		}

		body, err := jsjson.DecodeBody(r)
		if err != nil {
			respond.Error(w, http.StatusInternalServerError, "Failed to update report", "UPDATE_ERROR")
			return
		}

		var title string
		object, isObject := body.(map[string]any)
		if isObject {
			title, _ = object["title"].(string)
		}
		if body == nil {
			_, err := deps.Queries.GetReportForReportRoutes(r.Context(), reportID)
			if errors.Is(err, sql.ErrNoRows) {
				respond.Error(w, http.StatusNotFound, "Report not found", "NOT_FOUND")
				return
			}
			respond.Error(w, http.StatusInternalServerError, "Failed to update report", "UPDATE_ERROR")
			return
		}
		updated, err := reportlib.UpdateTitle(r.Context(), deps.Queries, reportID, title, nowUnix())
		if errors.Is(err, sql.ErrNoRows) {
			respond.Error(w, http.StatusNotFound, "Report not found", "NOT_FOUND")
			return
		}
		if err != nil {
			respond.Error(w, http.StatusInternalServerError, "Failed to update report", "UPDATE_ERROR")
			return
		}
		respond.JSON(w, http.StatusOK, updated)
	}
}

// ---- DELETE /api/reports/{id} ----

func deleteReportHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reportID, ok := parseReportID(r)
		if !ok {
			respond.Error(w, http.StatusBadRequest, "Invalid report ID", "INVALID_ID")
			return
		}

		err := reportlib.Delete(r.Context(), deps.Queries, reportID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			respond.Error(w, http.StatusNotFound, "Report not found", "NOT_FOUND")
			return
		case errors.Is(err, reportlib.ErrAcceptedReportAuditRequired):
			respond.Error(w, http.StatusConflict, err.Error(), "AUDIT_RECORD_REQUIRED")
			return
		case err != nil:
			log.Printf("DELETE /api/reports/[id] error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to delete report", "DELETE_ERROR")
			return
		}
		respond.JSON(w, http.StatusOK, struct {
			Success bool `json:"success"`
		}{Success: true})
	}
}

// ---- POST /api/reports/{id}/regenerate-source ----

func regenerateSourceHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reportID, ok := parseReportID(r)
		if !ok {
			respond.Error(w, http.StatusBadRequest, "Invalid report ID", "INVALID_ID")
			return
		}

		bundle, err := reportlib.RegenerateSourceDrafts(r.Context(), deps.Queries, reportID, nowUnix())
		if err != nil {
			log.Printf("POST /api/reports/[id]/regenerate-source error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to regenerate source draft", "REGENERATE_ERROR")
			return
		}
		if bundle == nil {
			respond.Error(w, http.StatusNotFound, "Report not found", "NOT_FOUND")
			return
		}
		respond.JSON(w, http.StatusOK, bundleFrom(bundle))
	}
}

// reportBundleJSON 是 getReportBundle 的响应形状（GET /reports/{id} 与
// regenerate-source 共用）。
type reportBundleJSON struct {
	reportlib.ReportJSON
	Variants  []reportlib.VariantJSON  `json:"variants"`
	Snapshots []reportlib.SnapshotJSON `json:"snapshots"`
}

func bundleFrom(bundle *reportlib.ReportBundle) reportBundleJSON {
	return reportBundleJSON{ReportJSON: bundle.Report, Variants: bundle.Variants, Snapshots: bundle.Snapshots}
}

// nowUnix 是 `new Date()` 落库后的 Unix 秒。
func nowUnix() int64 { return timeNow().Unix() }

// timeNow 单独提出来，测试可以替换（当前实现就是 time.Now）。
var timeNow = func() time.Time { return time.Now() }

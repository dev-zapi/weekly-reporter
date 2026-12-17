package reports

import (
	"database/sql"
	"errors"
	"log"
	"math"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/dev-zapi/weekly-reporter/internal/api/jsjson"
	"github.com/dev-zapi/weekly-reporter/internal/api/respond"
	"github.com/dev-zapi/weekly-reporter/internal/reportannotations"
	reportlib "github.com/dev-zapi/weekly-reporter/internal/reports"
)

// 本文件复刻 PUT /api/reports/{id}/final：直接把用户手写的终版写进变体（不经过
// 生成会话）。ADR-0021 之后这仍是「直接编辑终版」的唯一入口。

func saveFinalHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reportID, ok := parseReportID(r)
		if !ok {
			respond.Error(w, http.StatusBadRequest, "Invalid report ID", "INVALID_ID")
			return
		}

		body, err := jsjson.DecodeBody(r)
		if err != nil {
			log.Printf("PUT /api/reports/[id]/final error: %v", err)
			saveFinalFailure(w, err)
			return
		}

		object, isObject := body.(map[string]any)
		if !isObject {
			if body == nil {
				// `body.variant` 在 null 上是 TypeError，route.ts 的 catch 回 500；
				// String(error) 带着 TypeError 名字，不要叠加 "Error: "。
				saveFinalFailure(w, newJSTypeError("Cannot read properties of null (reading 'variant')"))
				return
			}
			// 原始值上取属性得到 undefined，落进 INVALID_INPUT。
			respond.Error(w, http.StatusBadRequest, "Final content and audience variant are required", "INVALID_INPUT")
			return
		}

		variant := ""
		if value, present := object["variant"]; present {
			if text, isString := value.(string); isString && (text == "leadership" || text == "personal") {
				variant = text
			}
		}
		content, _ := object["content"].(string)
		if variant == "" || trimJS(content) == "" {
			respond.Error(w, http.StatusBadRequest, "Final content and audience variant are required", "INVALID_INPUT")
			return
		}
		if value, present := object["templateId"]; present {
			if _, isString := value.(string); !isString {
				respond.Error(w, http.StatusBadRequest, "templateId must be a string", "INVALID_INPUT")
				return
			}
		}
		if value, present := object["aiStyleKey"]; present {
			if _, isString := value.(string); !isString {
				respond.Error(w, http.StatusBadRequest, "aiStyleKey must be a string", "INVALID_INPUT")
				return
			}
		}

		// 模板与风格都只写「解析出来的快照」，因此先把两者解析出来（顺序照
		// route.ts：模板 → 风格 → 变体）。
		var templateSnapshot *reportlib.TemplateSelection
		if value, present := object["templateId"]; present {
			templateID, _ := value.(string)
			selection, err := reportlib.GetTemplateSelection(r.Context(), deps.Queries, templateID)
			if err != nil {
				log.Printf("PUT /api/reports/[id]/final error: %v", err)
				saveFinalFailure(w, err)
				return
			}
			if selection == nil {
				respond.Error(w, http.StatusBadRequest, "Unknown template: "+templateID, "VALIDATION_ERROR")
				return
			}
			templateSnapshot = selection
		}

		var aiStyleKey *string
		if value, present := object["aiStyleKey"]; present {
			styleKey, _ := value.(string)
			styleRow, err := deps.Queries.GetAIStyleByKeyForAI(r.Context(), styleKey)
			if errors.Is(err, sql.ErrNoRows) {
				respond.Error(w, http.StatusBadRequest, "Unknown AI style: "+styleKey, "VALIDATION_ERROR")
				return
			}
			if err != nil {
				log.Printf("PUT /api/reports/[id]/final error: %v", err)
				saveFinalFailure(w, err)
				return
			}
			key := styleRow.Key
			aiStyleKey = &key
		}

		var expectedSourceRevision *int64
		if value := object["sourceRevision"]; value != nil {
			revision, ok := nonnegativeRevision(value)
			if !ok {
				// Preserve SOURCE_REVISION_CONFLICT for an invalid source revision.
				revision = -1
			}
			expectedSourceRevision = &revision
		}
		var expectedFinalRevision *int64
		if value := object["expectedFinalRevision"]; value != nil {
			revision, ok := nonnegativeRevision(value)
			if !ok {
				respond.Error(w, http.StatusBadRequest, "expectedFinalRevision must be a nonnegative integer", "INVALID_INPUT")
				return
			}
			expectedFinalRevision = &revision
		}

		result, err := reportlib.SaveFinal(r.Context(), deps.Queries, reportlib.SaveFinalInput{
			ReportID:               reportID,
			Audience:               variant,
			Content:                trimJS(content),
			ExpectedSourceRevision: expectedSourceRevision,
			ExpectedFinalRevision:  expectedFinalRevision,
			Template:               templateSnapshot,
			AIStyleKey:             aiStyleKey,
			UpdatedAt:              nowUnix(),
		})
		if writeFinalScopeError(w, err) {
			return
		}
		switch {
		case err != nil:
			log.Printf("PUT /api/reports/[id]/final error: %v", err)
			saveFinalFailure(w, err)
		case result.LegacyReport != nil:
			respond.JSON(w, http.StatusOK, struct {
				reportlib.ReportJSON
				FinalRevision    int64                    `json:"finalRevision"`
				AnnotationImpact reportannotations.Impact `json:"annotationImpact"`
			}{*result.LegacyReport, result.LegacyReport.LegacyFinalRevision, result.AnnotationImpact})
		default:
			respond.JSON(w, http.StatusOK, struct {
				*reportlib.VariantJSON
				AnnotationImpact reportannotations.Impact `json:"annotationImpact"`
			}{result.Variant, result.AnnotationImpact})
		}
	}
}

func previewFinalImpactHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reportID, ok := annotationReportID(w, r)
		if !ok {
			return
		}
		var request struct {
			Content               string `json:"content"`
			SourceRevision        *int64 `json:"sourceRevision"`
			ExpectedFinalRevision *int64 `json:"expectedFinalRevision"`
		}
		if !decodeAnnotationBody(w, r, &request) {
			return
		}
		variant := chi.URLParam(r, "variant")
		content := trimJS(request.Content)
		if content == "" || (variant != "personal" && variant != "leadership") {
			respond.Error(w, http.StatusBadRequest, "Final content and audience variant are required", "INVALID_INPUT")
			return
		}
		for _, revision := range []*int64{request.SourceRevision, request.ExpectedFinalRevision} {
			if revision != nil && (*revision < 0 || *revision > 1<<53-1) {
				respond.Error(w, http.StatusBadRequest, "Revisions must be nonnegative integers", "INVALID_INPUT")
				return
			}
		}
		result, err := reportlib.PreviewFinalImpact(r.Context(), deps.Queries, reportlib.SaveFinalInput{
			ReportID: reportID, Audience: variant, Content: content,
			ExpectedSourceRevision: request.SourceRevision, ExpectedFinalRevision: request.ExpectedFinalRevision,
		})
		if !writeFinalScopeError(w, err) {
			writeAnnotationResponse(w, http.StatusOK, result, err)
		}
	}
}

func writeFinalScopeError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, reportlib.ErrReportNotFound):
		respond.Error(w, http.StatusNotFound, "Report not found", "NOT_FOUND")
	case errors.Is(err, reportlib.ErrVariantNotFound):
		respond.Error(w, http.StatusNotFound, "Report variant not found", "VARIANT_NOT_FOUND")
	case errors.Is(err, reportlib.ErrSourceRevisionConflict):
		respond.Error(w, http.StatusConflict, "The source draft has changed. Regenerate the final version from the latest draft.", "SOURCE_REVISION_CONFLICT")
	case errors.Is(err, reportlib.ErrFinalRevisionConflict):
		respond.Error(w, http.StatusConflict, "The final version has changed. Reload and review it before saving.", "FINAL_REVISION_CONFLICT")
	default:
		return false
	}
	return true
}

// Revisions travel as JSON numbers and must round-trip through JavaScript.
func nonnegativeRevision(value any) (int64, bool) {
	number, ok := jsInteger(value)
	return int64(number), ok && number >= 0 && number <= 1<<53-1
}

// saveFinalFailure 复刻 route.ts 的 catch：500 + SAVE_FINAL_ERROR + details。
// details 是 `String(error)`：普通 Error 实例带 "Error: " 前缀，显式标记的
// TypeError 等保留自己的名字。
func saveFinalFailure(w http.ResponseWriter, err error) {
	respond.JSON(w, http.StatusInternalServerError, struct {
		Error   string `json:"error"`
		Code    string `json:"code"`
		Details string `json:"details"`
	}{Error: "Failed to save final version", Code: "SAVE_FINAL_ERROR", Details: jsErrorString(err)})
}

// jsInteger 复刻 `Number.isInteger(value)`（JSON 值域）。
func jsInteger(value any) (float64, bool) {
	number, ok := value.(float64)
	if !ok {
		return 0, false
	}
	if math.IsNaN(number) || math.IsInf(number, 0) || number != math.Trunc(number) {
		return 0, false
	}
	return number, true
}

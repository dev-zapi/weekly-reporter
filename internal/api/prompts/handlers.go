package prompts

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/dev-zapi/weekly-reporter/internal/api/aiseed"
	"github.com/dev-zapi/weekly-reporter/internal/api/jsdate"
	"github.com/dev-zapi/weekly-reporter/internal/api/jsjson"
	"github.com/dev-zapi/weekly-reporter/internal/api/jsparse"
	"github.com/dev-zapi/weekly-reporter/internal/api/respond"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

// listStylesHandler 复刻 GET /api/prompts/styles：先 ensureSeed，再按
// createdAt 升序返回 {styles}。
func listStylesHandler(deps Deps, seeder *Seeder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		seeder.Ensure(r.Context(), deps.Queries)

		rows, err := ListStyles(r.Context(), deps.Queries)
		if err != nil {
			log.Printf("GET /api/prompts/styles error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to load styles", "FETCH_ERROR")
			return
		}

		styles := make([]StyleWithConfigJSON, 0, len(rows))
		for _, row := range rows {
			styles = append(styles, StyleWithConfigView(row))
		}
		respond.JSON(w, http.StatusOK, struct {
			Styles []StyleWithConfigJSON `json:"styles"`
		}{Styles: styles})
	}
}

// createStyleHandler 复刻 POST /api/prompts/styles。
func createStyleHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := jsjson.DecodeBody(r)
		if err != nil {
			log.Printf("POST /api/prompts/styles error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to create style", "CREATE_ERROR")
			return
		}

		input, ok := ParseStyleCreate(body)
		if !ok {
			respondValidation(w)
			return
		}

		var row db.AiStyle
		err = deps.Queries.InImmediateTx(r.Context(), func(tx *db.Queries) error {
			if err := aiseed.EnsureStyles(r.Context(), tx); err != nil {
				return err
			}
			change, err := PrepareStyleCreate(r.Context(), tx, input)
			if err != nil {
				return err
			}
			row, err = change.Apply(r.Context(), tx, time.Now())
			return err
		})
		if err != nil {
			log.Printf("POST /api/prompts/styles error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to create style", "CREATE_ERROR")
			return
		}

		respond.JSON(w, http.StatusCreated, struct {
			Style StyleJSON `json:"style"`
		}{Style: StyleView(row)})
	}
}

// getStyleHandler 复刻 GET /api/prompts/styles/{id}。
func getStyleHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		row, err := getAIStyle(deps, r)
		if errors.Is(err, sql.ErrNoRows) {
			respond.Error(w, http.StatusNotFound, "Style not found", "STYLE_NOT_FOUND")
			return
		}
		if err != nil {
			respond.Error(w, http.StatusInternalServerError, "Failed to load style", "FETCH_ERROR")
			return
		}

		respond.JSON(w, http.StatusOK, struct {
			Style StyleJSON `json:"style"`
		}{Style: StyleView(row)})
	}
}

// updateStyleHandler 复刻 PUT /api/prompts/styles/{id}。
//
// 顺序照 route.ts：body 解析 → partial 校验 → updateAIStyle（不存在 → 404）。
// An omitted temperature retains the stored value.
func updateStyleHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := jsjson.DecodeBody(r)
		if err != nil {
			log.Printf("PUT /api/prompts/styles/[id] error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to update style", "UPDATE_ERROR")
			return
		}

		input, ok := ParseStyleUpdate(body)
		if !ok {
			respondValidation(w)
			return
		}

		id, found := parseStyleID(r)
		if !found {
			respond.Error(w, http.StatusNotFound, "Style not found", "STYLE_NOT_FOUND")
			return
		}

		var row db.AiStyle
		err = deps.Queries.InImmediateTx(r.Context(), func(tx *db.Queries) error {
			existing, err := GetStyleByID(r.Context(), tx, id)
			if err != nil {
				return err
			}
			change, err := PrepareStyleUpdate(r.Context(), tx, existing, input)
			if err != nil {
				return err
			}
			row, err = change.Apply(r.Context(), tx, time.Now())
			return err
		})
		if errors.Is(err, sql.ErrNoRows) {
			respond.Error(w, http.StatusNotFound, "Style not found", "STYLE_NOT_FOUND")
			return
		}
		if errors.Is(err, ErrStyleDefaultRequired) {
			respond.Error(w, http.StatusBadRequest, err.Error(), "VALIDATION_ERROR")
			return
		}
		if err != nil {
			log.Printf("PUT /api/prompts/styles/[id] error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to update style", "UPDATE_ERROR")
			return
		}

		respond.JSON(w, http.StatusOK, struct {
			Style StyleJSON `json:"style"`
		}{Style: StyleView(row)})
	}
}

// deleteStyleHandler 复刻 DELETE /api/prompts/styles/{id}。
//
// 注意 route.ts 的状态码推导：`result.error === 'Style not found' ? 404 : 400`，
// 而 deleteAIStyle 返回的是中文错误串（风格不存在 / 无法删除最后一个风格 /
// 默认风格不能删除…），所以业务失败恒为 400。这是现有行为，照抄。
func deleteStyleHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, found := parseStyleID(r)
		if !found {
			respondDeleteFailure(w, "风格不存在")
			return
		}

		err := deps.Queries.InImmediateTx(r.Context(), func(tx *db.Queries) error {
			existing, err := GetStyleByID(r.Context(), tx, id)
			if err != nil {
				return err
			}
			change, err := PrepareStyleDelete(r.Context(), tx, existing)
			if err != nil {
				return err
			}
			return change.Apply(r.Context(), tx, time.Now())
		})
		switch {
		case errors.Is(err, sql.ErrNoRows):
			respondDeleteFailure(w, "风格不存在")
			return
		case errors.Is(err, ErrLastStyle), errors.Is(err, ErrDeleteDefaultStyle):
			respondDeleteFailure(w, err.Error())
			return
		case err != nil:
			log.Printf("DELETE /api/prompts/styles/[id] error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to delete style", "DELETE_ERROR")
			return
		}

		respond.JSON(w, http.StatusOK, struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
		}{Success: true, Message: "Style deleted"})
	}
}

// setDefaultStyleHandler 复刻 PATCH /api/prompts/styles/{id}（设为默认风格）。
func setDefaultStyleHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, found := parseStyleID(r)
		if !found {
			respond.Error(w, http.StatusNotFound, "Style not found", "STYLE_NOT_FOUND")
			return
		}

		var row db.AiStyle
		err := deps.Queries.InImmediateTx(r.Context(), func(tx *db.Queries) error {
			existing, err := GetStyleByID(r.Context(), tx, id)
			if err != nil {
				return err
			}
			change, err := PrepareStyleDefault(r.Context(), tx, existing)
			if err != nil {
				return err
			}
			row, err = change.Apply(r.Context(), tx, time.Now())
			return err
		})
		if errors.Is(err, sql.ErrNoRows) {
			respond.Error(w, http.StatusNotFound, "Style not found", "STYLE_NOT_FOUND")
			return
		}
		if err != nil {
			log.Printf("PATCH /api/prompts/styles/[id] error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to set default style", "UPDATE_ERROR")
			return
		}

		respond.JSON(w, http.StatusOK, struct {
			Style   StyleJSON `json:"style"`
			Message string    `json:"message"`
		}{Style: StyleView(row), Message: "Style set as default"})
	}
}

// systemPromptJSON 是 system_prompts 行的响应形状。
type systemPromptJSON struct {
	ID         int64  `json:"id"`
	Key        string `json:"key"`
	Label      string `json:"label"`
	PromptText string `json:"promptText"`
	CreatedAt  string `json:"createdAt"`
	UpdatedAt  string `json:"updatedAt"`
}

func toSystemPromptJSON(row db.SystemPrompt) systemPromptJSON {
	return systemPromptJSON{
		ID:         row.ID,
		Key:        row.Key,
		Label:      row.Label,
		PromptText: row.PromptText,
		CreatedAt:  jsdate.ISOStringFromUnix(row.CreatedAt),
		UpdatedAt:  jsdate.ISOStringFromUnix(row.UpdatedAt),
	}
}

// listSystemPromptsHandler 复刻 GET /api/prompts/system：先 ensureSeed，
// 再按 key 升序返回 {prompts}。
func listSystemPromptsHandler(deps Deps, seeder *Seeder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		seeder.Ensure(r.Context(), deps.Queries)

		rows, err := deps.Queries.ListSystemPromptsForPromptRoutes(r.Context())
		if err != nil {
			log.Printf("GET /api/prompts/system error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to load system prompts", "FETCH_ERROR")
			return
		}

		prompts := make([]systemPromptJSON, 0, len(rows))
		for _, row := range rows {
			prompts = append(prompts, toSystemPromptJSON(row))
		}
		respond.JSON(w, http.StatusOK, struct {
			Prompts []systemPromptJSON `json:"prompts"`
		}{Prompts: prompts})
	}
}

// updateSystemPromptHandler 复刻 PUT /api/prompts/system。
//
// 顺序：systemPromptSchema 校验 → key 白名单 → 存在性 → 更新。key 取自原始
// body（不是校验输出）。
func updateSystemPromptHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := jsjson.DecodeBody(r)
		if err != nil {
			log.Printf("PUT /api/prompts/system error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to update system prompt", "UPDATE_ERROR")
			return
		}

		promptText, ok := parseSystemPromptBody(body)
		if !ok {
			respondValidation(w)
			return
		}

		object, _ := body.(map[string]any)
		key, keyOK := object["key"].(string)
		if !keyOK || (key != "check" && key != "generate") {
			respond.JSON(w, http.StatusBadRequest, respond.ErrorBody{
				Error: "Invalid prompt key",
				Code:  "VALIDATION_ERROR",
			})
			return
		}

		if _, err := deps.Queries.GetSystemPromptForPromptRoutes(r.Context(), key); errors.Is(err, sql.ErrNoRows) {
			respond.Error(w, http.StatusNotFound, "System prompt not found", "NOT_FOUND")
			return
		} else if err != nil {
			log.Printf("PUT /api/prompts/system error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to update system prompt", "UPDATE_ERROR")
			return
		}

		row, err := deps.Queries.UpdateSystemPromptForPromptRoutes(r.Context(), db.UpdateSystemPromptForPromptRoutesParams{
			PromptText: promptText,
			UpdatedAt:  time.Now().Unix(),
			Key:        key,
		})
		if err != nil {
			log.Printf("PUT /api/prompts/system error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to update system prompt", "UPDATE_ERROR")
			return
		}

		respond.JSON(w, http.StatusOK, struct {
			Prompt systemPromptJSON `json:"prompt"`
		}{Prompt: toSystemPromptJSON(row)})
	}
}

// getAIStyle 按路径参数取风格行；parseInt 失败（NaN）等价于「查不到」。
func getAIStyle(deps Deps, r *http.Request) (db.AiStyle, error) {
	id, ok := parseStyleID(r)
	if !ok {
		return db.AiStyle{}, sql.ErrNoRows
	}
	return GetStyleByID(r.Context(), deps.Queries, id)
}

// parseStyleID 复刻 route.ts 里的 `parseInt(id)`（无 radix）。
func parseStyleID(r *http.Request) (int64, bool) {
	return jsparse.ParseInt(chi.URLParam(r, "id"))
}

// respondValidation 复刻 zod 失败的 400 形状（prompts 路由不带 details）。
func respondValidation(w http.ResponseWriter) {
	respond.Error(w, http.StatusBadRequest, "Validation failed", "VALIDATION_ERROR")
}

// respondDeleteFailure 写 deleteAIStyle 的业务失败：route.ts 恒用 400。
func respondDeleteFailure(w http.ResponseWriter, message string) {
	respond.JSON(w, http.StatusBadRequest, respond.ErrorBody{
		Error: message,
		Code:  "DELETE_ERROR",
	})
}

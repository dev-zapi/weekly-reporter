package templates

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/dev-zapi/weekly-reporter/internal/api/respond"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

// listHandler 复刻 GET /api/templates：{official, user}。
//
// 用户模板没有 ORDER BY（route.ts 的 db.select() 不带 orderBy），按 SQLite 的
// rowid 顺序返回；空表回 [] 而不是 null。
func listHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		list, err := List(r.Context(), deps.Queries, "")
		if err != nil {
			log.Printf("GET /api/templates error: %v", err)
			respondJSONDetails(w, http.StatusInternalServerError, "Failed to load templates", "FETCH_ERROR", err)
			return
		}
		respond.JSON(w, http.StatusOK, list)
	}
}

// createHandler 复刻 POST /api/templates。
//
// 未提供的 description/tags 落 NULL；未提供的 aiStyle 走列默认值 'formal'
// （drizzle 对带默认值的列在 insert 时显式填默认值，见 probe）。
func createHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := decodeBody(r)
		if err != nil {
			log.Printf("POST /api/templates error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to create template", "CREATE_ERROR")
			return
		}

		template, err := PrepareCreate(body)
		if err != nil {
			respondValidation(w)
			return
		}

		row, err := Insert(r.Context(), deps.Queries, template, time.Now())
		if err != nil {
			log.Printf("POST /api/templates error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to create template", "CREATE_ERROR")
			return
		}

		respond.JSON(w, http.StatusCreated, struct {
			Template TemplateJSON `json:"template"`
		}{Template: TemplateView(row)})
	}
}

// getHandler 复刻 GET /api/templates/{id}。
//
// parseInt 失败（NaN）在 drizzle 里绑定成「永不匹配」的参数，查询照常执行并
// 返回空集，所以最终是 404 而不是 400。
func getHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		row, err := GetUser(r.Context(), deps.Queries, chi.URLParam(r, "id"))
		if errors.Is(err, sql.ErrNoRows) {
			respond.Error(w, http.StatusNotFound, "Template not found", "TEMPLATE_NOT_FOUND")
			return
		}
		if err != nil {
			respond.Error(w, http.StatusInternalServerError, "Failed to load template", "FETCH_ERROR")
			return
		}

		respond.JSON(w, http.StatusOK, struct {
			Template TemplateJSON `json:"template"`
		}{Template: TemplateView(row)})
	}
}

// updateHandler 复刻 PUT /api/templates/{id}。
//
// 顺序照 route.ts：先解析 body（失败 → 500 UPDATE_ERROR），再查行（不存在 →
// 404），最后判断 style-only。body 为 JSON null 时 `Object.keys(null)` 抛
// TypeError → 500 UPDATE_ERROR。
func updateHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := decodeBody(r)
		if err != nil {
			log.Printf("PUT /api/templates/[id] error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to update template", "UPDATE_ERROR")
			return
		}

		id := chi.URLParam(r, "id")
		var row db.Template
		err = deps.Queries.InImmediateTx(r.Context(), func(tx *db.Queries) error {
			existing, err := GetUser(r.Context(), tx, id)
			if err != nil {
				return err
			}
			template, err := PrepareUpdate(existing, body)
			if err != nil {
				return err
			}
			row, err = Update(r.Context(), tx, template, time.Now())
			return err
		})
		if errors.Is(err, sql.ErrNoRows) {
			respond.Error(w, http.StatusNotFound, "Template not found", "TEMPLATE_NOT_FOUND")
			return
		}
		if errors.Is(err, ErrValidation) {
			respondValidation(w)
			return
		}
		if err != nil {
			log.Printf("PUT /api/templates/[id] error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to update template", "UPDATE_ERROR")
			return
		}

		respond.JSON(w, http.StatusOK, struct {
			Template TemplateJSON `json:"template"`
		}{Template: TemplateView(row)})
	}
}

// deleteHandler 复刻 DELETE /api/templates/{id}。
func deleteHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		err := deps.Queries.InImmediateTx(r.Context(), func(tx *db.Queries) error {
			template, err := GetUser(r.Context(), tx, id)
			if err != nil {
				return err
			}
			return Delete(r.Context(), tx, template.ID)
		})
		if errors.Is(err, sql.ErrNoRows) {
			respond.Error(w, http.StatusNotFound, "Template not found", "TEMPLATE_NOT_FOUND")
			return
		}
		if err != nil {
			log.Printf("DELETE /api/templates/[id] error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to delete template", "DELETE_ERROR")
			return
		}

		respond.JSON(w, http.StatusOK, struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
		}{Success: true, Message: "Template deleted"})
	}
}

// cloneHandler 复刻 POST /api/templates/clone。
//
// sourceId 前缀决定来源：official-* 查静态种子，user-* 查库；两者都没有命中
// 时是 400 TEMPLATE_NOT_FOUND。新模板的 description/tags 恒为 undefined
// （克隆只复制名称、正文与风格）。
func cloneHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := decodeBody(r)
		if err != nil {
			log.Printf("POST /api/templates/clone error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to clone template", "CLONE_ERROR")
			return
		}

		var row db.Template
		err = deps.Queries.InImmediateTx(r.Context(), func(tx *db.Queries) error {
			template, _, err := PrepareClone(r.Context(), tx, body)
			if err != nil {
				return err
			}
			row, err = Insert(r.Context(), tx, template, time.Now())
			return err
		})
		if errors.Is(err, ErrValidation) {
			respondValidation(w)
			return
		}
		if errors.Is(err, sql.ErrNoRows) {
			respond.Error(w, http.StatusBadRequest, "Source template not found", "TEMPLATE_NOT_FOUND")
			return
		}
		if err != nil {
			log.Printf("POST /api/templates/clone error: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to clone template", "CLONE_ERROR")
			return
		}

		respond.JSON(w, http.StatusCreated, struct {
			Template TemplateJSON `json:"template"`
			Message  string       `json:"message"`
		}{Template: TemplateView(row), Message: "Template cloned successfully"})
	}
}

// renderHandler 复刻 GET /api/templates/{id}/render：确定性渲染器已移除，
// 恒回 410 + TEMPLATE_RENDER_REMOVED（route.test.ts 的同用例集转到 Go）。
func renderHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		respond.JSON(w, http.StatusGone, respond.ErrorBody{
			Error: "周报模板不再由系统直接渲染，请使用终版生成接口",
			Code:  "TEMPLATE_RENDER_REMOVED",
		})
	}
}

// respondValidation 复刻 zod 失败的 400 形状（templates 路由不带 details）。
func respondValidation(w http.ResponseWriter) {
	respond.Error(w, http.StatusBadRequest, "Validation failed", "VALIDATION_ERROR")
}

// respondJSONDetails 写 GET 列表的 500 形状：{error, code, details}，
// details 是 String(error)（诊断字段，文本不构成契约）。
func respondJSONDetails(w http.ResponseWriter, status int, message, code string, err error) {
	respond.JSON(w, status, struct {
		Error   string `json:"error"`
		Code    string `json:"code"`
		Details string `json:"details"`
	}{Error: message, Code: code, Details: "Error: " + err.Error()})
}

package plans

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/dev-zapi/weekly-reporter/internal/api/respond"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

func createPlanItemHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := decodeJSON(r)
		if err != nil || body == nil {
			respond.Error(w, http.StatusInternalServerError, "Failed to create plan item", "CREATE_ERROR")
			return
		}
		var result Item
		ctx := r.Context()
		err = deps.Queries.InImmediateTx(ctx, func(tx *db.Queries) error {
			var err error
			result, err = CreateItem(ctx, tx, objectBody(body), nowUnix())
			return err
		})
		if err != nil {
			operationError(w, err, "Failed to create plan item", "CREATE_ERROR")
			return
		}
		respond.JSON(w, http.StatusCreated, result)
	}
}

func boolToInt(v bool) int64 {
	if v {
		return 1
	}
	return 0
}

// itemPeriodJSON 是 GET /api/plan-items/{id} 里的周期身份投影。
type itemPeriodJSON struct {
	ID          int64  `json:"id"`
	Scope       string `json:"scope"`
	PeriodStart string `json:"periodStart"`
	PeriodEnd   string `json:"periodEnd"`
}

type ItemDetail struct {
	Item
	Period        *itemPeriodJSON `json:"period"`
	DeferralChain []int64         `json:"deferralChain"`
	Referrers     []planReferrer  `json:"referrers"`
}

func GetItem(ctx context.Context, q *db.Queries, id int64) (ItemDetail, error) {
	item, err := getItem(ctx, q, id)
	if err != nil {
		return ItemDetail{}, err
	}
	result := ItemDetail{Item: toPlanItemJSON(item)}
	plan, err := q.GetPeriodPlan(ctx, item.PeriodPlanID)
	if err == nil {
		result.Period = &itemPeriodJSON{plan.ID, plan.Scope, plan.PeriodStart, plan.PeriodEnd}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return ItemDetail{}, err
	}
	result.DeferralChain, err = fulfillmentChain(ctx, q, id)
	if err != nil {
		return ItemDetail{}, err
	}
	result.Referrers, err = planReferrers(ctx, q, id)
	return result, err
}

func getPlanItemHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := parseIntBase10(chi.URLParam(r, "id"))
		if !ok {
			respond.JSON(w, http.StatusBadRequest, respond.ErrorBody{Error: "Invalid item ID"})
			return
		}
		result, err := GetItem(r.Context(), deps.Queries, id)
		if err != nil {
			operationError(w, err, "Failed to fetch plan item", "FETCH_ERROR")
			return
		}
		respond.JSON(w, http.StatusOK, result)
	}
}

func updatePlanItemHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := parseIntBase10(chi.URLParam(r, "id"))
		if !ok {
			respond.JSON(w, http.StatusBadRequest, respond.ErrorBody{Error: "Invalid item ID"})
			return
		}
		body, err := decodeJSON(r)
		if err != nil || body == nil {
			respond.Error(w, http.StatusInternalServerError, "Failed to update plan item", "UPDATE_ERROR")
			return
		}
		var result Item
		ctx := r.Context()
		err = deps.Queries.InImmediateTx(ctx, func(tx *db.Queries) error {
			var err error
			result, err = UpdateItem(ctx, tx, id, objectBody(body), nowUnix())
			return err
		})
		if err != nil {
			operationError(w, err, "Failed to update plan item", "UPDATE_ERROR")
			return
		}
		respond.JSON(w, http.StatusOK, result)
	}
}

// errPositionUnbindable 表示 route.ts 会把该 position 原始值交给 drizzle，而
// SQLite 驱动在写入阶段拒绝它（null 撞 NOT NULL，布尔/数组/对象在绑定阶段抛错）。
// route.ts 的 catch 把这类错误统一翻成 500 UPDATE_ERROR。
var errPositionUnbindable = errors.New("position is not bindable to an integer column")

// applyUpdateFields 把 body 里出现的字段折成 COALESCE(narg) 参数：
// 未出现的字段保持 nil，SQL 侧即「不改这一列」。
func applyUpdateFields(
	text **string,
	status **string,
	priority **string,
	isImportant **int64,
	isUrgent **int64,
	projectScope **string,
	position **int64,
	body map[string]any,
) error {
	if raw, ok := body["text"]; ok {
		if value, isString := asString(raw); isString {
			trimmed := trimJS(value)
			*text = &trimmed
		}
	}
	if raw, ok := body["status"]; ok {
		if value, isString := asString(raw); isString {
			*status = &value
		}
	}
	if raw, ok := body["priority"]; ok {
		if value, isString := asString(raw); isString {
			*priority = &value
		}
	}
	if raw, ok := body["isImportant"]; ok {
		if value, isBool := raw.(bool); isBool {
			n := boolToInt(value)
			*isImportant = &n
		}
	}
	if raw, ok := body["isUrgent"]; ok {
		if value, isBool := raw.(bool); isBool {
			n := boolToInt(value)
			*isUrgent = &n
		}
	}
	if raw, ok := body["projectScope"]; ok {
		if value, isString := asString(raw); isString {
			*projectScope = &value
		}
	}
	if raw, ok := body["position"]; ok {
		// route.ts 把原始值直接交给 drizzle：null 撞 NOT NULL 约束，布尔/数组/对象
		// 让 better-sqlite3 在绑定阶段抛错，三者都落进 catch → 500 UPDATE_ERROR。
		// 这里显式对齐，而不是静默忽略整列。
		if raw == nil || unbindableJSON(raw) {
			return errPositionUnbindable
		}
		if value, convertible := asID(raw); convertible {
			*position = &value
			return nil
		}
		// 非数字字符串（"abc"）与非整数（5.5）在 route.ts 里按 SQLite 亲和性存成
		// TEXT/REAL 并回 200。Go 的 position 参数是 int64，承载不了这两种形态：
		// 保持原值、状态码仍是 200。这是已裁剪输入集的书面记录，冻结消费者
		// （SPA/skills）只发整数。
	}
	return nil
}

// Deletion clears child parent links and inbound citations while preserving deferral history.
func deletePlanItemHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := parseIntBase10(chi.URLParam(r, "id"))
		if !ok {
			respond.JSON(w, http.StatusBadRequest, respond.ErrorBody{Error: "Invalid item ID"})
			return
		}
		ctx := r.Context()
		err := deps.Queries.InImmediateTx(ctx, func(tx *db.Queries) error {
			return DeleteItem(ctx, tx, id, nowUnix(), false)
		})
		if err != nil {
			operationError(w, err, "Failed to delete plan item", "DELETE_ERROR")
			return
		}
		respond.JSON(w, http.StatusOK, struct {
			Deleted bool `json:"deleted"`
		}{Deleted: true})
	}
}

package plans

import (
	"cmp"
	"context"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"

	"github.com/dev-zapi/weekly-reporter/internal/api/respond"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

// 本文件是 GET /api/plan-items/{id}/fulfillment 的 handler，逐条对照
// src/app/api/plan-items/[id]/fulfillment/route.ts。

// fulfillmentHandler 复刻 GET /api/plan-items/{id}/fulfillment。
func fulfillmentHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		itemID, ok := parseIntBase10(chi.URLParam(r, "id"))
		if !ok {
			respond.JSON(w, http.StatusBadRequest, respond.ErrorBody{Error: "Invalid item ID"})
			return
		}

		result, err := Fulfillment(r.Context(), deps.Queries, itemID)
		if err != nil {
			operationError(w, err, "Failed to fetch fulfilling events", "FETCH_ERROR")
			return
		}
		respond.JSON(w, http.StatusOK, struct {
			Events []FulfillmentEvent `json:"events"`
		}{Events: result})
	}
}

func Fulfillment(ctx context.Context, q *db.Queries, itemID int64) ([]FulfillmentEvent, error) {
	if _, err := getItem(ctx, q, itemID); err != nil {
		return nil, err
	}
	events, err := fulfillingEvents(ctx, q, itemID)
	slices.SortFunc(events, func(a, b FulfillmentEvent) int { return cmp.Compare(a.ID, b.ID) })
	return events, err
}

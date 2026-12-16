package settings

import (
	"encoding/json"
	"net/http"
	"slices"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/api/respond"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/modelconfig"
)

func verifyEffortHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Protocol        string `json:"protocol"`
			APIURL          string `json:"apiUrl"`
			Model           string `json:"model"`
			ReasoningEffort string `json:"reasoningEffort"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16_000)).Decode(&body); err != nil ||
			!modelconfig.AllowsEffort(body.Protocol, body.ReasoningEffort) {
			respond.Error(w, http.StatusBadRequest, "Select a reasoning level to verify", "INVALID_INPUT")
			return
		}
		ctx := r.Context()
		config, err := deps.Queries.GetAIConfigForAI(ctx)
		if err != nil || body.Protocol != config.Protocol || body.APIURL != config.ApiUrl || body.Model != config.Model {
			respond.Error(w, http.StatusConflict, "Save the model connection before verifying its reasoning levels", "AI_MODEL_CHANGED")
			return
		}
		cfg := aiclient.Config{Protocol: config.Protocol, BaseURL: config.ApiUrl, APIKey: config.ApiKey, Model: config.Model}
		if !aiclient.VerifyReasoningEffort(ctx, cfg, body.ReasoningEffort) {
			respond.Error(w, http.StatusUnprocessableEntity, "The provider did not verify that reasoning level", "AI_EFFORT_UNVERIFIED")
			return
		}

		var params modelconfig.Parameters
		var changed bool
		err = deps.Queries.InImmediateTx(ctx, func(q *db.Queries) error {
			current, err := q.GetAIConfigForAI(ctx)
			if err != nil {
				return err
			}
			if current != config {
				changed = true
				return nil
			}
			params, err = modelconfig.Read(ctx, q, config.Protocol, config.ApiUrl, config.Model)
			if err != nil {
				return err
			}
			if !slices.Contains(params.VerifiedEfforts, body.ReasoningEffort) {
				params.VerifiedEfforts = append(params.VerifiedEfforts, body.ReasoningEffort)
			}
			return params.Save(ctx, q, config.Protocol, config.ApiUrl)
		})
		if changed {
			respond.Error(w, http.StatusConflict, "The model connection changed while verifying", "AI_MODEL_CHANGED")
			return
		}
		if err != nil {
			respond.Error(w, http.StatusInternalServerError, "Failed to save the verification result", "SAVE_ERROR")
			return
		}
		respond.JSON(w, http.StatusOK, params)
	}
}

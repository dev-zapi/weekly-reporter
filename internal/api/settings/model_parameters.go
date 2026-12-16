package settings

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"slices"

	"github.com/dev-zapi/weekly-reporter/internal/api/respond"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/modelconfig"
)

type modelParametersJSON struct {
	Current *modelconfig.Parameters  `json:"current,omitempty"`
	Models  []modelconfig.Parameters `json:"models,omitempty"`
}

func getModelParametersHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var result modelParametersJSON
		ctx := r.Context()
		err := deps.Queries.InTx(ctx, func(q *db.Queries) error {
			config, err := q.GetAIConfigForAI(ctx)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			fallback := modelconfig.DefaultParameters(config.Protocol, config.Model)
			result.Current = &fallback
			rows, err := q.ListModelParameters(ctx, db.ListModelParametersParams{Protocol: config.Protocol, ApiUrl: config.ApiUrl})
			if err != nil {
				return err
			}
			for _, row := range rows {
				model, err := modelconfig.FromRow(row)
				if err != nil {
					return err
				}
				if model.Model == config.Model {
					result.Current = &model
				}
				result.Models = append(result.Models, model)
			}
			return nil
		})
		if err != nil {
			log.Printf("GET AI model parameters: %v", err)
			respond.Error(w, http.StatusInternalServerError, "Failed to load model parameters", "FETCH_ERROR")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		respond.JSON(w, http.StatusOK, result)
	}
}

var errInvalidModelParameters = errors.New("Invalid model parameters. Temperature must be supported by the model and reasoning levels must be verified.")

func saveModelParameters(ctx context.Context, q *db.Queries, saved, existing *aiConfigRow, fields map[string]any) error {
	if key, _ := fields["apiKey"].(string); existing != nil && key == saved.APIKey && (existing.APIKey != saved.APIKey || existing.APIURL != saved.APIURL || existing.Protocol != saved.Protocol) {
		// Replacing credentials can change which upstream account serves a model.
		if err := q.ClearModelVerification(ctx, db.ClearModelVerificationParams{Protocol: saved.Protocol, ApiUrl: saved.APIURL}); err != nil {
			return err
		}
	}
	parameters, err := modelconfig.Read(ctx, q, saved.Protocol, saved.APIURL, saved.Model)
	if err != nil {
		return err
	}
	if raw, present := fields["temperature"]; present {
		parameters.Temperature = nil
		if raw != nil {
			value, valid := raw.(float64)
			if !valid || !modelconfig.AllowsTemperature(saved.Protocol, saved.Model, value) {
				return errInvalidModelParameters
			}
			parameters.Temperature = &value
		}
	}
	if raw, present := fields["enabledEfforts"]; present {
		requested, valid := raw.([]any)
		if !valid {
			return errInvalidModelParameters
		}
		parameters.EnabledEfforts = []string{}
		for _, value := range requested {
			effort, valid := value.(string)
			if !valid || !slices.Contains(parameters.VerifiedEfforts, effort) || !modelconfig.AllowsEffort(saved.Protocol, effort) ||
				slices.Contains(parameters.EnabledEfforts, effort) {
				return errInvalidModelParameters
			}
			parameters.EnabledEfforts = append(parameters.EnabledEfforts, effort)
		}
	}
	return parameters.Save(ctx, q, saved.Protocol, saved.APIURL)
}

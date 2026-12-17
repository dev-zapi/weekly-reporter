package modelconfig

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

type Parameters struct {
	Model            string   `json:"model"`
	Temperature      *float64 `json:"temperature,omitempty"`
	TemperatureLimit *float64 `json:"temperatureLimit,omitempty"`
	VerifiedEfforts  []string `json:"verifiedEfforts,omitempty"`
	EnabledEfforts   []string `json:"enabledEfforts,omitempty"`
}

func Read(ctx context.Context, q *db.Queries, protocol, apiURL, model string) (Parameters, error) {
	row, err := q.GetModelParameters(ctx, db.GetModelParametersParams{Protocol: protocol, ApiUrl: apiURL, Model: model})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return DefaultParameters(protocol, model), nil
	case err != nil:
		return Parameters{}, err
	default:
		return FromRow(row)
	}
}

func DefaultParameters(protocol, model string) Parameters {
	params := Parameters{Model: model}
	if limit, ok := aiclient.TemperatureLimit(protocol, model); ok {
		params.TemperatureLimit = &limit
	}
	return params
}

func FromRow(row db.AiModelParameter) (Parameters, error) {
	params := DefaultParameters(row.Protocol, row.Model)
	params.Temperature = row.Temperature
	if err := json.Unmarshal([]byte(row.VerifiedEffortsJson), &params.VerifiedEfforts); err != nil {
		return Parameters{}, err
	}
	if err := json.Unmarshal([]byte(row.EnabledEffortsJson), &params.EnabledEfforts); err != nil {
		return Parameters{}, err
	}
	params.EnabledEfforts = slices.DeleteFunc(params.EnabledEfforts, func(effort string) bool {
		return !slices.Contains(params.VerifiedEfforts, effort) || !AllowsEffort(row.Protocol, effort)
	})
	return params, nil
}

func (p Parameters) Save(ctx context.Context, q *db.Queries, protocol, apiURL string) error {
	verified, _ := json.Marshal(p.VerifiedEfforts)
	enabled, _ := json.Marshal(p.EnabledEfforts)
	return q.SaveModelParameters(ctx, db.SaveModelParametersParams{
		Protocol: protocol, ApiUrl: apiURL, Model: p.Model, Temperature: p.Temperature,
		VerifiedEffortsJson: string(verified), EnabledEffortsJson: string(enabled),
	})
}

func AllowsEffort(protocol, effort string) bool {
	switch protocol {
	case aiclient.ProtocolAnthropic:
		return slices.Contains([]string{"low", "medium", "high", "max"}, effort)
	case aiclient.ProtocolOpenAI, aiclient.ProtocolOpenAICompatible:
		return slices.Contains([]string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}, effort)
	default:
		return false
	}
}

func AllowsTemperature(protocol, model string, temperature float64) bool {
	maximum, supported := aiclient.TemperatureLimit(protocol, model)
	return supported && !math.IsNaN(temperature) && temperature >= 0 && temperature <= maximum
}

// TemperatureFor returns the exact value the adapter will send, if any. Explicit
// effort and temperature use separate request modes for proxies that disallow mixing them.
func (p Parameters) TemperatureFor(protocol, effort string) *float64 {
	if p.Temperature == nil || effort != "" || !AllowsTemperature(protocol, p.Model, *p.Temperature) {
		return nil
	}
	return p.Temperature
}

type Configuration struct {
	Client     aiclient.Config
	Parameters Parameters
}

// Current snapshots the model connection and parameters together.
func Current(ctx context.Context, q *db.Queries) (Configuration, error) {
	row, err := q.GetCurrentModelConfiguration(ctx)
	if err != nil {
		return Configuration{}, err
	}
	params, err := FromRow(db.AiModelParameter{
		Protocol: row.Protocol, Model: row.Model, Temperature: row.Temperature,
		VerifiedEffortsJson: row.VerifiedEffortsJson, EnabledEffortsJson: row.EnabledEffortsJson,
	})
	return Configuration{
		Client:     aiclient.Config{Protocol: row.Protocol, BaseURL: row.ApiUrl, APIKey: row.ApiKey, Model: row.Model},
		Parameters: params,
	}, err
}

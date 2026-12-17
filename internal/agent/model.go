package agent

import (
	"net/url"
	"slices"

	"github.com/dev-zapi/weekly-reporter/internal/modelconfig"
)

type ModelParameters struct {
	ProviderHost             string   `json:"providerHost,omitempty"`
	Temperature              *float64 `json:"temperature,omitempty"`
	RequestedReasoningEffort string   `json:"requestedReasoningEffort,omitempty"`
	ReasoningEffort          string   `json:"reasoningEffort,omitempty"`
	EffortFallback           bool     `json:"effortFallback,omitempty"`
}

func turnModelParameters(config modelconfig.Configuration, requested string) *ModelParameters {
	parameters := &ModelParameters{RequestedReasoningEffort: requested}
	if endpoint, err := url.Parse(config.Client.BaseURL); err == nil {
		parameters.ProviderHost = endpoint.Host
	}
	if requested != "" {
		if slices.Contains(config.Parameters.EnabledEfforts, requested) {
			parameters.ReasoningEffort = requested
		} else {
			parameters.EffortFallback = true
		}
	}
	parameters.Temperature = config.Parameters.TemperatureFor(config.Client.Protocol, parameters.ReasoningEffort)
	return parameters
}

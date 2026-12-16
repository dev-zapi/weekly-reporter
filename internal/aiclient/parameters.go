package aiclient

// TemperatureLimit returns the protocol's accepted range for a sampling-capable model.
func TemperatureLimit(protocol, model string) (float64, bool) {
	switch protocol {
	case ProtocolAnthropic:
		return 1, !anthropicCapabilitiesFor(model).rejectsSamplingParameters
	case ProtocolOpenAI, ProtocolOpenAICompatible:
		return 2, !isOpenAIReasoningModel(model)
	default:
		return 0, false
	}
}

// ReasoningFields maps an explicit effort to the wire fields shared by Agent
// requests and Settings verification. An empty effort delegates to the provider.
func ReasoningFields(protocol, effort string) map[string]any {
	if effort == "" {
		return nil
	}
	switch protocol {
	case ProtocolOpenAI:
		return map[string]any{"reasoning": map[string]any{"effort": effort}}
	case ProtocolOpenAICompatible:
		return map[string]any{"reasoning_effort": effort}
	case ProtocolAnthropic:
		return map[string]any{
			"thinking":      map[string]any{"type": "adaptive"},
			"output_config": map[string]any{"effort": effort},
		}
	default:
		return nil
	}
}

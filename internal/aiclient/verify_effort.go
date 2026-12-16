package aiclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/openai/openai-go/v3"
)

// VerifyReasoningEffort checks that the same streaming endpoint used by the
// Agent rejects an invalid effort and accepts the requested one. The negative
// control keeps gateways that silently discard the field in the unknown state.
func VerifyReasoningEffort(ctx context.Context, cfg Config, effort string) bool {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	probe := func(value string) (bool, error) {
		provider := NewStepProvider(cfg, nil, WithReplayOutputItems(true))
		hadText := false
		_, err := provider.RunStep(ctx, StepRequest{
			Messages:        []TranscriptMessage{{Role: "user", Text: "Reply with only OK."}},
			MaxOutputTokens: 1024,
			OmitTemperature: true,
			ReasoningEffort: value,
		}, func(event Event) error {
			hadText = hadText || (event.Kind == EventTextDelta && strings.TrimSpace(event.Text) != "")
			return nil
		})
		return hadText, err
	}
	_, err := probe("invalid_effort_for_capability_check")
	if !rejectedEffort(err) {
		return false
	}
	hadText, err := probe(effort)
	return hadText && err == nil
}

func rejectedEffort(err error) bool {
	var (
		compatError    *StatusError
		responsesError *openai.Error
		anthropicError *anthropic.Error
	)
	var status int
	var detail string
	switch {
	case errors.As(err, &compatError):
		var body struct {
			Error struct {
				Message string `json:"message"`
				Param   string `json:"param"`
			} `json:"error"`
		}
		_ = json.Unmarshal([]byte(compatError.Body), &body)
		status, detail = compatError.StatusCode, body.Error.Message+" "+body.Error.Param
	case errors.As(err, &responsesError):
		status, detail = responsesError.StatusCode, responsesError.Message+" "+responsesError.Param
	case errors.As(err, &anthropicError):
		status, detail = anthropicError.StatusCode, anthropicError.Message
	}
	return (status == http.StatusBadRequest || status == http.StatusUnprocessableEntity) &&
		strings.Contains(strings.ToLower(detail), "effort")
}

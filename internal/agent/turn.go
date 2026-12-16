package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/engine"
)

const (
	maxModelSteps   = 12
	maxOutputTokens = 4096
	contextBytes    = 120_000
	saveInterval    = 500 * time.Millisecond
)

type StreamEvent struct {
	engine.WireEvent
	Receipt         *ReadReceipt     `json:"receipt,omitempty"`
	ModelParameters *ModelParameters `json:"modelParameters,omitempty"`
}

func (s *Service) RunTurn(prepared PreparedTurn, emit func(StreamEvent) error) {
	turn := &prepared.Turn
	status := "completed"
	var message *string
	defer func() {
		prepared.cancel()
		s.mu.Lock()
		delete(s.running, turn.ID)
		s.mu.Unlock()
	}()

	emitWire := func(event engine.WireEvent) error {
		return emit(StreamEvent{WireEvent: event})
	}
	err := emit(StreamEvent{
		WireEvent:       engine.WireEvent{Type: "start", TurnID: &turn.ID, Protocol: &turn.Protocol, Model: &turn.Model},
		ModelParameters: turn.ModelParameters,
	})
	if err == nil {
		message, err = s.runModel(prepared, turn, emit)
	}
	switch {
	case prepared.ctx.Err() != nil:
		status = "aborted"
	case err != nil:
		log.Printf("Agent turn %d failed: %v", turn.ID, err)
		status = "failed"
		message = ptr("The Agent turn could not finish. Check the model settings and try again.")
	}

	// The client may have disconnected. Commit accepted progress and release
	// the running turn independently of the request context.
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(prepared.ctx), 5*time.Second)
	defer cancel()
	steps, _ := json.Marshal(turn.Steps)
	finishedAt := s.now().UnixMilli()
	err = s.queries.FinishAgentTurn(finishCtx, db.FinishAgentTurnParams{
		ID: turn.ID, Status: status, StepsJson: string(steps), ErrorMessage: message, FinishedAt: &finishedAt,
	})
	if err != nil {
		log.Printf("Agent turn %d could not persist its final state: %v", turn.ID, err)
		_ = emitWire(engine.WireEvent{Type: "error", Message: ptr("Could not save the Agent turn.")})
		return
	}
	if status == "failed" {
		_ = emitWire(engine.WireEvent{Type: "error", Message: message})
		return
	}
	_ = emitWire(engine.WireEvent{Type: "finish", Status: &status})
}

func (s *Service) runModel(prepared PreparedTurn, turn *Turn, emit func(StreamEvent) error) (*string, error) {
	ctx := prepared.ctx
	system := prepared.system + "\nBrowser timezone: " + turn.TimeZone +
		". Request time: " + prepared.requestTime.Format(time.RFC3339) +
		". The work week is Sunday through Friday, with Saturday assigned to the next work week."
	history, size, err := s.transcript(ctx, prepared.sessionID, turn.Sequence, len(system), turn.Message)
	if err != nil {
		return nil, err
	}
	model := s.provider(prepared.model, []aiclient.Tool{eventTool}, aiclient.WithReplayOutputItems(true))
	request := aiclient.StepRequest{
		System: system, Messages: history, MaxOutputTokens: maxOutputTokens, OmitTemperature: true,
	}
	if parameters := turn.ModelParameters; parameters != nil {
		request.ReasoningEffort = parameters.ReasoningEffort
		if parameters.Temperature != nil {
			request.OmitTemperature = false
			request.Temperature = *parameters.Temperature
		}
	}
	lastSave := s.now()
	save := func() error {
		raw, err := json.Marshal(turn.Steps)
		if err != nil {
			return err
		}
		lastSave = s.now()
		return s.queries.SaveAgentTurnSteps(ctx, db.SaveAgentTurnStepsParams{ID: turn.ID, StepsJson: string(raw)})
	}

	for range maxModelSteps {
		err := emit(StreamEvent{WireEvent: engine.WireEvent{Type: "working", Label: ptr("Working")}})
		if err != nil {
			return nil, err
		}

		turn.Steps = append(turn.Steps, Step{})
		step := &turn.Steps[len(turn.Steps)-1]
		var text strings.Builder
		result, err := model.RunStep(ctx, request, func(event aiclient.Event) error {
			var wire engine.WireEvent
			switch event.Kind {
			case aiclient.EventTextDelta:
				text.WriteString(event.Text)
				wire = engine.WireEvent{Type: "text-delta", Text: &event.Text}
			case aiclient.EventReasoningDelta:
				wire = engine.WireEvent{Type: "reasoning-delta", Text: &event.Text}
			case aiclient.EventToolInputStart, aiclient.EventToolInputDelta:
				wire = engine.WireEvent{Type: "tool-input-delta", ToolName: &event.ToolName}
			case aiclient.EventToolCall:
				wire = engine.WireEvent{Type: "tool-call", ToolName: &event.ToolName, ToolCallID: &event.ToolCallID}
			default:
				return nil
			}
			if s.now().Sub(lastSave) >= saveInterval && text.Len() != len(step.Text) {
				step.Text = text.String()
				if err := save(); err != nil {
					return err
				}
			}
			return emit(StreamEvent{WireEvent: wire})
		})
		step.Text = text.String()
		if err != nil {
			return nil, err
		}
		if result == nil {
			return nil, errors.New("model returned no step")
		}
		if len(result.ToolCalls) == 0 {
			return nil, nil
		}

		size += len(step.Text)
		outputs := make([]aiclient.FunctionOutputItem, 0, len(result.ToolCalls))
		for _, call := range result.ToolCalls {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			receipt, toolErr := s.readTimeline(ctx, call, prepared.requestTime)
			record := ToolRecord{ID: call.ID, Name: call.Name, Input: call.Input, Receipt: receipt}
			if toolErr != nil {
				record.Error = toolErr.Error()
			}
			step.Tools = append(step.Tools, record)
			if err := save(); err != nil {
				return nil, err
			}
			output := record.output()
			size += len(output) + len(record.Input)
			outputs = append(outputs, aiclient.FunctionOutputItem{CallID: call.ID, Name: call.Name, Output: output})
			if err := emit(StreamEvent{
				WireEvent: engine.WireEvent{Type: "tool-result", ToolName: &call.Name, ToolCallID: &call.ID},
				Receipt:   receipt,
			}); err != nil {
				return nil, err
			}
		}
		if size >= contextBytes {
			return ptr("This turn reached its context limit. You can continue in the same session."), nil
		}
		request.Messages = nil
		request.FunctionOutputs = outputs
		request.PreviousResponseID = result.ResponseID
	}
	return ptr("This turn reached its model step limit. You can continue in the same session."), nil
}

func (s *Service) transcript(ctx context.Context, sessionID, sequence int64, systemBytes int, message string) ([]aiclient.TranscriptMessage, int, error) {
	rows, err := s.queries.ListAgentTurns(ctx, db.ListAgentTurnsParams{
		SessionID: sessionID, BeforeSequence: sequence, PageSize: historyPageSize,
	})
	if err != nil {
		return nil, 0, err
	}
	// Keep the newest messages and their paired tool calls and results intact.
	// Older turns stay readable in the workspace.
	size := systemBytes + len(message)
	batches := make([][]aiclient.TranscriptMessage, 0, len(rows))
	for _, row := range rows {
		turn, err := turnFromRow(row)
		if err != nil {
			return nil, 0, err
		}
		batch, stepBytes := turn.transcript()
		if size+stepBytes > contextBytes/2 {
			break
		}
		batches = append(batches, batch)
		size += stepBytes
	}
	slices.Reverse(batches)
	history := slices.Concat(batches...)
	history = append(history, aiclient.TranscriptMessage{Role: "user", Text: message})
	return history, size, nil
}

func (turn Turn) transcript() ([]aiclient.TranscriptMessage, int) {
	history := []aiclient.TranscriptMessage{{Role: "user", Text: turn.Message}}
	size := len(turn.Message)
	for i, step := range turn.Steps {
		if step.Text == "" && len(step.Tools) == 0 {
			continue
		}
		message := aiclient.TranscriptMessage{Role: "assistant", Text: step.Text}
		size += len(step.Text)
		for j, record := range step.Tools {
			id := fmt.Sprintf("agent_%d_%d_%d", turn.ID, i, j)
			input := strings.TrimSpace(record.Input)
			if !strings.HasPrefix(input, "{") || !json.Valid([]byte(input)) {
				input = "{}"
			}
			output := record.output()
			message.ToolCalls = append(message.ToolCalls, aiclient.StepToolCall{ID: id, Name: record.Name, Input: input})
			message.FunctionOutputs = append(message.FunctionOutputs, aiclient.FunctionOutputItem{CallID: id, Name: record.Name, Output: output})
			size += len(input) + len(output)
		}
		history = append(history, message)
	}
	return history, size
}

func (record ToolRecord) output() string {
	if record.Receipt != nil {
		raw, _ := json.Marshal(record.Receipt)
		return string(raw)
	}
	raw, _ := json.Marshal(struct {
		Error string `json:"error"`
	}{Error: record.Error})
	return string(raw)
}

func ptr[T any](value T) *T { return &value }

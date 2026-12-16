package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/engine"
)

const (
	maxModelSteps   = 12
	maxOutputTokens = 4096
	saveInterval    = 500 * time.Millisecond
)

type StreamEvent struct {
	engine.WireEvent
	SyncReceipt     *SyncReceipt        `json:"syncReceipt,omitempty"`
	SyncProgress    *SyncBranchProgress `json:"syncProgress,omitempty"`
	Receipt         *ReadReceipt        `json:"receipt,omitempty"`
	ModelParameters *ModelParameters    `json:"modelParameters,omitempty"`
	WriteReceipt    *WriteReceipt       `json:"writeReceipt,omitempty"`
	PendingChange   *PendingChangeRef   `json:"pendingChange,omitempty"`
	ErrorCode       string              `json:"errorCode,omitempty"`
	Proposal        *ProposalRef        `json:"proposal,omitempty"`
}

func (s *Service) RunTurn(prepared PreparedTurn, emit func(StreamEvent) error) {
	turn := &prepared.Turn
	status := "completed"
	var message *string
	streamDisconnected := false
	send := func(event StreamEvent) error {
		err := emit(event)
		if err != nil {
			streamDisconnected = true
		}
		return err
	}
	defer func() {
		prepared.cancel(nil)
		s.mu.Lock()
		delete(s.running, turn.ID)
		s.mu.Unlock()
	}()

	emitWire := func(event engine.WireEvent) error {
		return send(StreamEvent{WireEvent: event})
	}
	err := send(StreamEvent{
		WireEvent:       engine.WireEvent{Type: "start", TurnID: &turn.ID, Protocol: &turn.Protocol, Model: &turn.Model},
		ModelParameters: turn.ModelParameters,
	})
	if err == nil {
		message, err = s.runModel(prepared, turn, send)
	}
	switch {
	case errors.Is(context.Cause(prepared.ctx), errStopped):
		status = "aborted"
		message = nil
	case prepared.ctx.Err() != nil || streamDisconnected:
		status = "aborted"
		message = ptr("The connection closed before this turn finished. Saved progress is available in this session.")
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
	system := strings.Replace(prepared.system, "Never claim to have written or changed anything. ", "", 1) +
		"\n" + taskInstructions + "\n" + manualEventInstructions + "\nUse collect_sources to inspect configured sources and propose a separately approved sync. Read pending_changes.get for the sync receipt before reporting its results.\nBrowser timezone: " + turn.TimeZone +
		". Request time: " + prepared.requestTime.Format(time.RFC3339) +
		". The work week is Sunday through Friday, with Saturday assigned to the next work week.\n" + enterWritingInstructions + "\n" + annotationInstructions
	if page := encodePageContext(turn.PageContext); page != nil {
		system += "\nCurrent page hints (this turn only): " + *page
	}
	budget := modelInputBudget(maxOutputTokens)
	history, size, evidence, err := s.transcript(ctx, prepared.sessionID, turn.Sequence, len(system), turn.Message, budget)
	if errors.Is(err, errContextLimit) {
		return ptr(contextLimitMessage), nil
	}
	if err != nil {
		return nil, err
	}
	model := s.provider(prepared.model, agentTools, aiclient.WithReplayOutputItems(true))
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
	save := func(queries *db.Queries) error {
		raw, err := json.Marshal(turn.Steps)
		if err != nil {
			return err
		}
		lastSave = s.now()
		return queries.SaveAgentTurnSteps(ctx, db.SaveAgentTurnStepsParams{ID: turn.ID, StepsJson: string(raw)})
	}

	var writing *WritingMaterialReceipt
	proposalCalled := false
	annotationReads := 0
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
				if err := save(s.queries); err != nil {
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

		size += len(step.Text) + messageOverhead
		outputs := make([]aiclient.FunctionOutputItem, 0, len(result.ToolCalls))
		var nextWriting *WritingMaterialReceipt
		for _, call := range result.ToolCalls {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			step.Tools = append(step.Tools, ToolRecord{ID: call.ID, Name: call.Name, Input: call.Input})
			record := &step.Tools[len(step.Tools)-1]
			switch {
			case call.Name == proposeFinalReport:
				if proposalCalled {
					record.Error, record.ErrorCode = errProposalLimit.Error(), "PROPOSAL_LIMIT"
				} else {
					proposalCalled = true
					if err := s.proposeFinal(ctx, prepared, turn, record, writing, save); err != nil {
						return nil, err
					}
				}
				record.Input = ""
			case call.Name == annotationTool.Name:
				target := writing
				if nextWriting != nil {
					target = nextWriting
				}
				if err := s.runAnnotationTool(ctx, prepared, turn, record, target, &annotationReads, evidence, save); err != nil {
					return nil, err
				}
			case writing != nil:
				if err := s.runScopedWritingTool(ctx, prepared, turn, record, *writing, save); err != nil {
					return nil, err
				}
			default:
				if err := s.runTool(ctx, prepared, turn, record, evidence, save); err != nil {
					return nil, err
				}
			}
			if record.Receipt != nil && record.Receipt.Operation == readWritingInputsOperation {
				var material WritingMaterialReceipt
				if err := json.Unmarshal(record.Receipt.Result, &material); err != nil {
					return nil, err
				}
				nextWriting = &material
			}
			if read := record.untrustedRead(turn.ID); read != nil {
				evidence = read
			}
			if record.WriteReceiptID == 0 && record.PendingChange == nil && record.Proposal == nil &&
				(record.Receipt == nil || record.Receipt.Operation != readWritingInputsOperation) {
				if err := save(s.queries); err != nil {
					return nil, err
				}
			}
			output := record.output()
			size += toolPairSize(record.ID, record.Name, record.Input, output)
			outputs = append(outputs, aiclient.FunctionOutputItem{CallID: call.ID, Name: call.Name, Output: output})
			if err := emit(StreamEvent{
				WireEvent: engine.WireEvent{Type: "tool-result", ToolName: &call.Name, ToolCallID: &call.ID},
				Receipt:   record.Receipt, WriteReceipt: record.writeReceipt, PendingChange: record.PendingChange, ErrorCode: record.ErrorCode, Proposal: record.Proposal,
			}); err != nil {
				return nil, err
			}
		}
		if nextWriting != nil && (writing == nil || writing.ReceiptID != nextWriting.ReceiptID) {
			writing = nextWriting
			messages, writingSize, err := s.writingContext(ctx, prepared.sessionID, turn, *writing, budget)
			if errors.Is(err, errContextLimit) {
				return ptr("The selected writing materials exceed the model context limit."), nil
			}
			if err != nil {
				return nil, err
			}
			size = writingSize
			model = s.provider(prepared.model, writingTools, aiclient.WithReplayOutputItems(true))
			request.System = writingInstructions
			request.Messages = messages
			request.FunctionOutputs = nil
			request.PreviousResponseID = ""
			continue
		}
		if size >= budget {
			return ptr(contextLimitMessage), nil
		}
		request.Messages = nil
		request.FunctionOutputs = outputs
		request.PreviousResponseID = result.ResponseID
	}
	return ptr("This turn reached its model step limit. You can continue in the same session."), nil
}

func (record ToolRecord) output() string {
	if record.writeReceipt != nil {
		raw, _ := json.Marshal(record.writeReceipt)
		return string(raw)
	}
	if record.PendingChange != nil {
		raw, _ := json.Marshal(record.PendingChange)
		return string(raw)
	}
	if record.Proposal != nil {
		raw, _ := json.Marshal(record.Proposal)
		return string(raw)
	}
	if record.Receipt != nil {
		raw, _ := json.Marshal(record.Receipt)
		return string(raw)
	}
	raw, _ := json.Marshal(struct {
		Error string `json:"error"`
		Code  string `json:"code,omitempty"`
	}{Error: record.Error, Code: record.ErrorCode})
	return string(raw)
}

func ptr[T any](value T) *T { return &value }

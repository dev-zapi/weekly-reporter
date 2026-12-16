package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

const (
	conservativeContextWindow = 32_768
	contextSafetyMargin       = 4_096
	messageOverhead           = 32
	contextLimitMessage       = "This session reached the model context limit. Start a new session to continue from the saved progress."
)

var errContextLimit = errors.New("Agent transcript exceeds input budget")

func modelInputBudget(outputTokens int) int {
	// Tool schemas use repeated ASCII JSON keys. Estimate their tokens separately
	// from transcript data, which is budgeted at one token per UTF-8 byte.
	tools, _ := json.Marshal(agentTools)
	return conservativeContextWindow - outputTokens - contextSafetyMargin - (len(tools)+2)/3
}

func (s *Service) transcript(ctx context.Context, sessionID, sequence int64, systemBytes int, message string, budget int) ([]aiclient.TranscriptMessage, int, *ChangeEvidence, error) {
	history, size, evidence, err := s.replayTranscript(ctx, sessionID, sequence, systemBytes, message, budget, false)
	if errors.Is(err, errContextLimit) {
		// When recent full turns consume the remaining space, retry with their
		// references and decisions before stopping the conversation.
		return s.replayTranscript(ctx, sessionID, sequence, systemBytes, message, budget, true)
	}
	return history, size, evidence, err
}

func (s *Service) replayTranscript(ctx context.Context, sessionID, sequence int64, systemBytes int, message string, budget int, compacting bool) ([]aiclient.TranscriptMessage, int, *ChangeEvidence, error) {
	size := systemBytes + len(message) + 2*messageOverhead
	if size > budget {
		return nil, 0, nil, errContextLimit
	}
	batches := [][]aiclient.TranscriptMessage{}
	var evidence *ChangeEvidence
	for {
		rows, err := s.queries.ListAgentTurns(ctx, db.ListAgentTurnsParams{
			SessionID: sessionID, BeforeSequence: sequence, PageSize: historyPageSize,
		})
		if err != nil {
			return nil, 0, nil, err
		}
		for _, row := range rows {
			turn, err := loadTurn(ctx, s.queries, row)
			if err != nil {
				return nil, 0, nil, err
			}
			if evidence == nil {
				evidence = turn.latestUntrustedRead()
			}
			var batch []aiclient.TranscriptMessage
			var batchSize int
			if !compacting {
				batch, batchSize = turn.transcript()
				compacting = len(batches) > 0 && size+batchSize > budget/2
			}
			if compacting || size+batchSize > budget {
				compacting = true
				batch, batchSize = turn.compactTranscript()
			}
			if size+batchSize > budget {
				return nil, 0, nil, errContextLimit
			}
			batches = append(batches, batch)
			size += batchSize
			sequence = row.Sequence
		}
		if len(rows) < historyPageSize {
			break
		}
	}
	slices.Reverse(batches)
	history := slices.Concat(batches...)
	history = append(history, aiclient.TranscriptMessage{Role: "user", Text: message})
	return history, size, evidence, nil
}

func (turn Turn) transcript() ([]aiclient.TranscriptMessage, int) {
	history := []aiclient.TranscriptMessage{{Role: "user", Text: turn.Message}}
	size := len(turn.Message) + messageOverhead
	if turn.Skill != nil {
		label := fmt.Sprintf("Built-in skill used in turn %d: %s (%s).", turn.ID, turn.Skill.ID, turn.Skill.Version)
		history = append(history, aiclient.TranscriptMessage{Role: "assistant", Text: label})
		size += len(label) + messageOverhead
	}
	for i, step := range turn.Steps {
		text := step.Text
		if step.SyncReceipt != nil {
			text = step.SyncReceipt.transcriptSummary()
		}
		if text == "" && len(step.Tools) == 0 {
			continue
		}
		message := aiclient.TranscriptMessage{Role: "assistant", Text: text}
		size += len(text) + messageOverhead
		for j, record := range step.Tools {
			id := fmt.Sprintf("agent_%d_%d_%d", turn.ID, i, j)
			input := strings.TrimSpace(record.Input)
			if !strings.HasPrefix(input, "{") || !json.Valid([]byte(input)) {
				input = "{}"
			}
			output := record.output()
			message.ToolCalls = append(message.ToolCalls, aiclient.StepToolCall{ID: id, Name: record.Name, Input: input})
			message.FunctionOutputs = append(message.FunctionOutputs, aiclient.FunctionOutputItem{CallID: id, Name: record.Name, Output: output})
			size += toolPairSize(id, record.Name, input, output)
		}
		history = append(history, message)
	}
	return history, size
}

func toolPairSize(id, name, input, output string) int {
	return 2*(len(id)+len(name)+messageOverhead) + len(input) + len(output)
}

func (turn Turn) compactTranscript() ([]aiclient.TranscriptMessage, int) {
	// Retain the request, decisions, and exact tool references from older
	// turns. The timeline bodies remain available in the stored receipts.
	type skillReference struct {
		ID           string `json:"id"`
		Version      string `json:"version"`
		ResumeTurnID int64  `json:"resumeTurnId,omitempty"`
	}
	type writeReference struct {
		ID         int64  `json:"id"`
		Operation  string `json:"operation"`
		ResourceID int64  `json:"resourceId"`
		Modified   bool   `json:"modified,omitempty"`
		UndoneAt   *int64 `json:"undoneAt,omitempty"`
	}
	archive := struct {
		ID            int64            `json:"id"`
		Status        string           `json:"status"`
		Skill         *skillReference  `json:"skill,omitempty"`
		Steps         []Step           `json:"steps"`
		WriteReceipts []writeReference `json:"writeReceipts,omitempty"`
	}{ID: turn.ID, Status: turn.Status, Steps: slices.Clone(turn.Steps)}
	for _, receipt := range turn.WriteReceipts {
		archive.WriteReceipts = append(archive.WriteReceipts, writeReference{
			receipt.ID, receipt.Operation, receipt.ResourceID, receipt.Modified, receipt.UndoneAt,
		})
	}
	if turn.Skill != nil {
		archive.Skill = &skillReference{turn.Skill.ID, turn.Skill.Version, turn.Skill.ResumeTurnID}
	}
	for i, step := range archive.Steps {
		if step.SyncReceipt != nil {
			archive.Steps[i].Text = step.SyncReceipt.transcriptSummary()
			archive.Steps[i].SyncReceipt = nil
		}
		archive.Steps[i].Tools = slices.Clone(step.Tools)
		for j, record := range step.Tools {
			if record.Receipt == nil {
				continue
			}
			receipt := *record.Receipt
			receipt.Result = compactResourceReferences(receipt.Result)
			receipt.Events = slices.Clone(receipt.Events)
			for k := range receipt.Events {
				receipt.Events[k].Content = ""
				receipt.Events[k].Truncated = false
			}
			archive.Steps[i].Tools[j].Receipt = &receipt
		}
	}
	raw, _ := json.Marshal(archive)
	summary := "Archived turn. Tool results retain the original query, resource references and cursors. Resource bodies are omitted.\n" + string(raw)
	return []aiclient.TranscriptMessage{
		{Role: "user", Text: turn.Message},
		{Role: "assistant", Text: summary},
	}, len(turn.Message) + len(summary) + 2*messageOverhead
}

// compactResourceReferences preserves the result hierarchy and leaves resource
// bodies in the stored receipt. RawMessage preserves full precision for IDs.
func compactResourceReferences(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	switch raw[0] {
	case '{':
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil {
			return nil
		}
		references := make(map[string]json.RawMessage)
		for field, value := range fields {
			switch field {
			case "data", "plan", "items", "item", "childItems", "inheritedChildGroups", "attachCandidates",
				"sourcePeriod", "sources", "official", "user", "template", "styles", "style",
				"report", "reports", "variants", "identity", "tags", "events", "referrers", "commentReferrers", "annotationReferrers",
				"comments", "annotations", "replies", "changes", "sessions", "result":
				if projected := compactResourceReferences(value); projected != nil {
					references[field] = projected
				}
			case "variant", "nextCursor":
				if value[0] == '"' {
					references[field] = value
				} else if projected := compactResourceReferences(value); projected != nil {
					references[field] = projected
				}
			case "id", "key", "number", "name", "branches", "aiStyle", "scope", "periodStart", "periodEnd",
				"monthKey", "weekStart", "weekEnd", "weekPeriodStart", "weekPeriodEnd", "eventTime", "isDefault",
				"audience", "status", "finalStatus", "state", "version", "archived", "operation", "before", "page", "pageSize",
				"total", "nextOffset", "nextAfter", "hasMore", "emptySourceDraft", "ok", "found", "isLegacy", "contentAvailable":
				references[field] = value
			default:
				if strings.HasSuffix(field, "Id") || strings.HasSuffix(field, "Ids") ||
					strings.HasSuffix(field, "Revision") {
					references[field] = value
				}
			}
		}
		if len(references) == 0 {
			return nil
		}
		result, _ := json.Marshal(references)
		return result
	case '[':
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil {
			return nil
		}
		references := make([]json.RawMessage, 0, len(items))
		for _, item := range items {
			if projected := compactResourceReferences(item); projected != nil {
				references = append(references, projected)
			}
		}
		result, _ := json.Marshal(references)
		return result
	default:
		return nil
	}
}

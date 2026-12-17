package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/reports"
	"github.com/dev-zapi/weekly-reporter/internal/wiretime"
)

// A continuation reuses results from its explicit lineage. A new turn can
// still perform a new operation using the usual domain rules.
type skillContinuation struct {
	effects         map[string]ToolRecord
	materials       map[string]WritingMaterialReceipt
	proposals       []db.AgentFinalProposal
	receipts        string
	annotationTurns map[int64]Turn
}

func (s *Service) skillContinuation(ctx context.Context, sessionID int64, turn *Turn) (*skillContinuation, error) {
	if turn.Skill == nil || turn.Skill.ResumeTurnID == 0 {
		return nil, nil
	}
	continuation := &skillContinuation{
		effects: make(map[string]ToolRecord), materials: make(map[string]WritingMaterialReceipt),
		annotationTurns: make(map[int64]Turn),
	}
	seenChanges := make(map[int64]bool)
	seenWrites := make(map[int64]bool)
	seenProposals := make(map[int64]bool)
	var changes []PendingChange
	var writes []WriteReceipt
	var proposals []ProposalRef

	rows, err := s.queries.ListAgentSkillWorkflowTurns(ctx, db.ListAgentSkillWorkflowTurnsParams{
		SessionID: sessionID, CurrentID: turn.ID, WorkflowID: turn.Skill.WorkflowTurnID,
	})
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.ID == turn.Skill.WorkflowTurnID {
			continuation.receipts = fmt.Sprintf("Continuing skill workflow from turn %d. Original request time: %s. Original browser timezone: %s. Use the saved effective dates when continuing its original scope.\n",
				row.ID, time.Unix(row.CreatedAt, 0).UTC().Format(time.RFC3339), row.TimeZone)
		}
		origin, err := loadTurn(ctx, s.queries, row)
		if err != nil {
			return nil, err
		}
		if turn.Skill.ID == weeklyReportWriting {
			continuation.annotationTurns[origin.ID] = origin
		}
		for _, step := range origin.Steps {
			for _, record := range step.Tools {
				if change := record.PendingChange; change != nil && !seenChanges[change.ID] {
					seenChanges[change.ID] = true
					current, err := s.queries.GetSessionAgentPendingChange(ctx, db.GetSessionAgentPendingChangeParams{
						SessionID: sessionID, ID: change.ID,
					})
					if err != nil {
						return nil, err
					}
					changes = append(changes, pendingChangeFromRow(current))
				}
				if write := record.writeReceipt; write != nil && !seenWrites[write.ID] {
					seenWrites[write.ID] = true
					writes = append(writes, *write)
				}
				if proposal := record.Proposal; proposal != nil && !seenProposals[proposal.ID] {
					seenProposals[proposal.ID] = true
					saved, err := s.queries.GetAgentFinalProposal(ctx, db.GetAgentFinalProposalParams{
						SessionID: sessionID, ID: proposal.ID,
					})
					if err != nil {
						return nil, err
					}
					continuation.proposals = append(continuation.proposals, saved)
					proposals = append(proposals, proposalRef(saved))
				}
				if record.Receipt != nil && record.Receipt.Operation == readWritingInputsOperation {
					key := skillOperationKey(record)
					if _, exists := continuation.materials[key]; !exists && key != "" {
						var material WritingMaterialReceipt
						if err := json.Unmarshal(record.Receipt.Result, &material); err != nil {
							return nil, err
						}
						continuation.materials[key] = material
					}
				}
				if record.PendingChange != nil || record.writeReceipt != nil {
					key := skillOperationKey(record)
					if _, exists := continuation.effects[key]; !exists && key != "" {
						continuation.effects[key] = record
					}
				}
			}
		}
	}
	if len(changes)+len(writes)+len(proposals) > 0 {
		// The original transcript contains the operation inputs. Keep fresh
		// statuses and exact references here for changes confirmed after it ran.
		for i := range changes {
			changes[i].Diff, changes[i].Source = nil, nil
			if changes[i].Operation != syncOperation {
				changes[i].Result = compactResourceReferences(changes[i].Result)
			}
		}
		for i := range writes {
			writes[i].Result = nil
		}
		data, err := json.Marshal(struct {
			Changes   []PendingChange `json:"changes,omitempty"`
			Writes    []WriteReceipt  `json:"writes,omitempty"`
			Proposals []ProposalRef   `json:"proposals,omitempty"`
		}{changes, writes, proposals})
		if err != nil {
			return nil, err
		}
		continuation.receipts += "Saved continuation receipts from the server:\n" + string(data)
	}
	return continuation, nil
}

func skillOperationKey(record ToolRecord) string {
	var input toolInput
	if decodeObject(record.Input, &input) != nil {
		return ""
	}
	var params map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(input.Params)))
	decoder.UseNumber()
	if decoder.Decode(&params) != nil {
		return ""
	}
	operation := record.Name + "." + input.Operation
	switch operation {
	case eventCreateOperation:
		if value, ok := params["eventTime"].(string); ok {
			if instant, valid := wiretime.ParseOffsetInstant(value); valid {
				params["eventTime"] = instant.Instant.Unix()
			}
		}
	case planCommentAddOperation:
		if content, ok := params["content"].(string); ok {
			params["content"] = strings.TrimSpace(content)
		}
	case annotationReplyOperation:
		if body, ok := params["body"].(string); ok {
			params["body"] = strings.TrimSpace(body)
		}
	}
	raw, _ := json.Marshal(params)
	return operation + ":" + string(raw)
}

func (continuation *skillContinuation) reuseEffect(record *ToolRecord) bool {
	if continuation == nil {
		return false
	}
	original, ok := continuation.effects[skillOperationKey(*record)]
	if !ok {
		return false
	}
	record.WriteReceiptID, record.writeReceipt = original.WriteReceiptID, original.writeReceipt
	record.PendingChange = original.PendingChange
	return true
}

func (continuation *skillContinuation) reuseWritingMaterial(ctx context.Context, queries *db.Queries, record *ToolRecord) (bool, error) {
	if continuation == nil {
		return false, nil
	}
	var input toolInput
	if decodeObject(record.Input, &input) != nil || input.Operation != "read_writing_inputs" || input.Reason != "" {
		return false, nil
	}
	material, ok := continuation.materials[skillOperationKey(*record)]
	if !ok {
		return false, nil
	}
	_, err := proposalVariant(ctx, queries, material)
	if errors.Is(err, reports.ErrSourceRevisionConflict) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	raw, err := json.Marshal(material)
	if err != nil {
		return false, err
	}
	record.Receipt = &ReadReceipt{
		Operation: readWritingInputsOperation, Source: "Report writing materials", Result: raw, Untrusted: true,
	}
	return true, nil
}

func (continuation *skillContinuation) reuseProposal(record *ToolRecord, input finalProposalInput, material WritingMaterialReceipt, summary, handling []byte) bool {
	if continuation == nil {
		return false
	}
	for _, proposal := range continuation.proposals {
		if proposal.ReportID == material.ReportID && proposal.VariantID == material.VariantID &&
			proposal.SourceRevision == material.SourceRevision && proposal.WritingMaterialID == material.ReceiptID &&
			proposal.Content == input.Content && proposal.SummaryJson == string(summary) &&
			proposal.AnnotationHandlingJson == string(handling) {
			record.Input = ""
			record.Proposal = ptr(proposalRef(proposal))
			return true
		}
	}
	return false
}

func (continuation *skillContinuation) addReceipts(history []aiclient.TranscriptMessage) []aiclient.TranscriptMessage {
	if continuation == nil || continuation.receipts == "" {
		return history
	}
	// Keep the latest user request at the end of the reconstructed turn.
	last := history[len(history)-1]
	return append(history[:len(history)-1], aiclient.TranscriptMessage{Role: "assistant", Text: continuation.receipts}, last)
}

func (continuation *skillContinuation) receiptSize() int {
	if continuation == nil || continuation.receipts == "" {
		return 0
	}
	return len(continuation.receipts) + messageOverhead
}

var continueWritingRequest = regexp.MustCompile(`(?i)^\s*(?:(?:please|can you|could you)\s+)?(?:continue|resume)\b|^\s*(?:请|請)?(?:继续|繼續)`)

// The exact resumed turn and its explicit ancestry can supply annotation
// authorization. A switch to unrelated materials ends that inheritance.
func (continuation *skillContinuation) annotationOrigins(turn *Turn, material *WritingMaterialReceipt) []Turn {
	if continuation == nil || material == nil || turn.Skill == nil || annotationDeclined.MatchString(turn.Message) ||
		(turn.skillSelection.ResumeTurnID == 0 && !continueWritingRequest.MatchString(turn.Message)) {
		return nil
	}
	scope := annotationScope{ReportID: material.ReportID, Audience: material.Audience}
	if !scope.requestedBy(turn) || (turn.PageContext != nil && turn.PageContext.ReportID > 0 && turn.PageContext.ReportID != scope.ReportID) {
		return nil
	}
	var lineage []Turn
	for id := turn.Skill.ResumeTurnID; id != 0; {
		origin, ok := continuation.annotationTurns[id]
		if !ok || !scope.requestedBy(&origin) || annotationDeclined.MatchString(origin.Message) {
			return nil
		}
		var selected WritingMaterialReceipt
		for _, step := range origin.Steps {
			for _, record := range step.Tools {
				if record.Receipt != nil && record.Receipt.Operation == readWritingInputsOperation {
					if json.Unmarshal(record.Receipt.Result, &selected) != nil {
						return nil
					}
				}
			}
		}
		if selected.ReceiptID != material.ReceiptID || !scope.matches(&selected) {
			return nil
		}
		lineage = append(lineage, origin)
		if annotationRequested(origin.Message) {
			return lineage
		}
		if origin.Skill == nil || origin.Skill.ResumeTurnID >= id {
			return nil
		}
		id = origin.Skill.ResumeTurnID
	}
	return nil
}

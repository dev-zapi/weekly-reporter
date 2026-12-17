package agent

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/reportannotations"
	"github.com/dev-zapi/weekly-reporter/internal/reports"
)

const proposeFinalReport = "propose_final_report"

var finalProposalTool = aiclient.Tool{
	Name:        proposeFinalReport,
	Description: "Submit the complete Markdown candidate and a short summary for user review. Use the exact report, audience and receipt ID in the writing materials. Call this tool once per turn. Include the requested annotation actions for adoption, using the annotation IDs and revisions returned by report_annotations.",
	Parameters: json.RawMessage(`{
	  "type":"object","additionalProperties":false,
	  "required":["reportId","audience","receiptId","content","summary"],
	  "properties":{
	    "reportId":{"type":"integer","minimum":1},
	    "audience":{"type":"string","enum":["leadership","personal"]},
	    "receiptId":{"type":"integer","minimum":1},
	    "content":{"type":"string","minLength":1},
	    "summary":{"type":"array","items":{"type":"string"}},
	    "annotationHandling":{"type":"array","items":{
	      "type":"object","additionalProperties":false,"required":["annotationId","expectedRevision","action"],
	      "properties":{
	        "annotationId":{"type":"integer","minimum":1},
	        "expectedRevision":{"type":"integer","minimum":1},
	        "action":{"type":"string","enum":["resolve","reanchor","resolve_and_reanchor"]},
	        "anchor":{"type":"object","additionalProperties":false,"description":"Select an exact quote with optional context in the candidate, or its blockIndex and blockId with optional code-point start and end.","properties":{
	          "blockIndex":{"type":"integer","minimum":0},"blockId":{"type":"string"},
	          "start":{"type":"integer","minimum":0},"end":{"type":"integer","minimum":1},
	          "exact":{"type":"string"},"prefix":{"type":"string"},"suffix":{"type":"string"}
	        }},
	        "reply":{"type":"string","minLength":1}
	      }
	    }}
	  }
	}`),
}

var (
	ErrAnnotationReviewConflict = errors.New("The reviewed annotations changed or an action cannot be applied. Review the updated annotations before adopting.")
	ErrAgentGenerationPaused    = errors.New("Agent proposal adoption is paused during legacy generation.")
	ErrProposalReviewed         = errors.New("The proposal has already been reviewed.")
	errProposalLimit            = errors.New("Only one final proposal is allowed per turn.")
	errWritingScope             = errors.New("Use the writing material receipt for this report and audience.")
	errEmptySourceDraft         = errors.New("The selected audience has no source draft to use for a final proposal.")
)

type ProposalRef struct {
	ID             int64  `json:"id"`
	SessionID      int64  `json:"sessionId"`
	TurnID         int64  `json:"turnId"`
	ReportID       int64  `json:"reportId"`
	Audience       string `json:"audience"`
	SourceRevision int64  `json:"sourceRevision"`
	Status         string `json:"status"`
}

type ProposalReview struct {
	ProposalRef
	Content                 string                                 `json:"content"`
	Summary                 []string                               `json:"summary"`
	CreatedAt               int64                                  `json:"createdAt"`
	ReviewedAt              *int64                                 `json:"reviewedAt,omitempty"`
	WritingMaterial         WritingMaterialReceipt                 `json:"writingMaterial"`
	BaselineContent         string                                 `json:"baselineContent"`
	FinalRevision           int64                                  `json:"finalRevision"`
	SourceChanged           bool                                   `json:"sourceChanged"`
	AnnotationImpact        reportannotations.Impact               `json:"annotationImpact"`
	AnnotationReview        []reportannotations.ProposalAnnotation `json:"annotationReview,omitempty"`
	AnnotationReviewVersion string                                 `json:"annotationReviewVersion,omitempty"`
	DirectEdits             []FinalDirectEdit                      `json:"directEdits,omitempty"`
}

type FinalDirectEdit struct {
	FinalRevision int64 `json:"finalRevision"`
	CreatedAt     int64 `json:"createdAt"`
}

type ProposalAdoption struct {
	Proposal                ProposalRef                            `json:"proposal"`
	Variant                 *reports.VariantJSON                   `json:"variant"`
	AnnotationImpact        reportannotations.Impact               `json:"annotationImpact"`
	AnnotationReview        []reportannotations.ProposalAnnotation `json:"annotationReview,omitempty"`
	AnnotationReviewVersion string                                 `json:"annotationReviewVersion,omitempty"`
	AnnotationHandling      []reportannotations.Annotation         `json:"annotationHandling,omitempty"`
}

type finalProposalInput struct {
	ReportID           int64                        `json:"reportId"`
	Audience           string                       `json:"audience"`
	ReceiptID          int64                        `json:"receiptId"`
	Content            string                       `json:"content"`
	Summary            []string                     `json:"summary"`
	AnnotationHandling []reportannotations.Handling `json:"annotationHandling,omitempty"`
}

func proposalRef(row db.AgentFinalProposal) ProposalRef {
	return ProposalRef{
		ID: row.ID, SessionID: row.SessionID, TurnID: row.TurnID, ReportID: row.ReportID, Audience: row.Audience,
		SourceRevision: row.SourceRevision, Status: row.Status,
	}
}

func (s *Service) proposeFinal(ctx context.Context, prepared PreparedTurn, turn *Turn, record *ToolRecord, selected *WritingMaterialReceipt, continuation *skillContinuation, save func(*db.Queries) error) error {
	var input finalProposalInput
	if err := decodeObject(record.Input, &input); err != nil || strings.TrimSpace(input.Content) == "" || input.Summary == nil {
		record.Error = "Provide a complete Markdown candidate and a short summary."
		record.ErrorCode = "INVALID_PROPOSAL"
		return nil
	}
	if selected == nil || selected.ReceiptID != input.ReceiptID || selected.ReportID != input.ReportID || selected.Audience != input.Audience {
		record.Error = errWritingScope.Error()
		record.ErrorCode = "WRITING_MATERIAL_REQUIRED"
		return nil
	}
	scope := annotationScope{ReportID: input.ReportID, Audience: input.Audience}
	if len(input.AnnotationHandling) > 0 && (!scope.requestedBy(turn) ||
		(!annotationRequested(turn.Message) && len(continuation.annotationOrigins(turn, selected)) == 0)) {
		record.Error, record.ErrorCode = "Include annotation actions only for the requested report and audience.", "ANNOTATION_REQUEST_REQUIRED"
		return nil
	}
	if err := reportannotations.ValidateHandling(input.AnnotationHandling); err != nil {
		record.Error, record.ErrorCode = err.Error(), "INVALID_ANNOTATION_HANDLING"
		return nil
	}
	for i := range input.AnnotationHandling {
		if reply := input.AnnotationHandling[i].Reply; reply != nil {
			*reply = strings.TrimSpace(*reply)
		}
	}
	handling, err := json.Marshal(input.AnnotationHandling)
	if err != nil {
		return err
	}
	summary, err := json.Marshal(input.Summary)
	if err != nil {
		return err
	}
	if continuation.reuseProposal(record, input, *selected, summary, handling) {
		return save(s.queries)
	}
	err = s.queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		current, err := tx.GetAgentTurn(ctx, db.GetAgentTurnParams{ID: turn.ID, SessionID: prepared.sessionID})
		if err != nil {
			return err
		}
		if current.Status != "running" {
			return errAppendStopped
		}
		material, err := loadWritingMaterial(ctx, tx, prepared.sessionID, input.ReceiptID)
		if err != nil {
			return err
		}
		if material.ReportID != input.ReportID || material.Audience != input.Audience {
			return errWritingScope
		}
		if material.EmptySourceDraft || material.SourceRevision < 1 || reports.IsEmptySourceDraft(material.SourceDraft) {
			return errEmptySourceDraft
		}
		if _, err := proposalVariant(ctx, tx, material); err != nil {
			return err
		}
		row, err := tx.CreateAgentFinalProposal(ctx, db.CreateAgentFinalProposalParams{
			SessionID: prepared.sessionID, TurnID: turn.ID, WritingMaterialID: material.ReceiptID,
			ReportID: material.ReportID, VariantID: material.VariantID, Audience: material.Audience,
			SourceRevision: material.SourceRevision, Content: input.Content, SummaryJson: string(summary), CreatedAt: s.now().Unix(),
			AnnotationHandlingJson: string(handling),
		})
		if errors.Is(err, sql.ErrNoRows) {
			return errProposalLimit
		}
		if err != nil {
			return err
		}
		// Full candidate content is stored in the proposal. The conversation carries the review reference.
		record.Input = ""
		record.Proposal = ptr(proposalRef(row))
		return save(tx)
	})
	if err == nil {
		return nil
	}
	record.Proposal = nil
	switch {
	case errors.Is(err, errEmptySourceDraft):
		record.ErrorCode = "EMPTY_SOURCE_DRAFT"
	case errors.Is(err, reports.ErrSourceRevisionConflict):
		record.ErrorCode = "SOURCE_REVISION_CONFLICT"
	case errors.Is(err, errProposalLimit):
		record.ErrorCode = "PROPOSAL_LIMIT"
	case errors.Is(err, errWritingScope):
		record.ErrorCode = "WRITING_MATERIAL_REQUIRED"
	default:
		return err
	}
	record.Error = err.Error()
	return nil
}

func proposalVariant(ctx context.Context, tx *db.Queries, material WritingMaterialReceipt) (*reports.VariantJSON, error) {
	variant, err := reports.GetReportVariant(ctx, tx, material.ReportID, material.Audience)
	if err != nil {
		return nil, err
	}
	if variant == nil || material.VariantID != variant.ID || material.SourceRevision != variant.SourceRevision {
		return variant, reports.ErrSourceRevisionConflict
	}
	return variant, nil
}

func (s *Service) ReviewProposal(ctx context.Context, sessionID, proposalID int64) (ProposalReview, error) {
	var review ProposalReview
	err := s.queries.InTx(ctx, func(tx *db.Queries) error {
		row, err := tx.GetAgentFinalProposal(ctx, db.GetAgentFinalProposalParams{SessionID: sessionID, ID: proposalID})
		if err != nil {
			return err
		}
		material, err := loadWritingMaterial(ctx, tx, sessionID, row.WritingMaterialID)
		if err != nil {
			return err
		}
		review = ProposalReview{
			ProposalRef: proposalRef(row), Content: row.Content, CreatedAt: agentWireTimestamp(row.CreatedAt), ReviewedAt: agentWireOptionalTimestamp(row.ReviewedAt),
			WritingMaterial: material,
		}
		if err := json.Unmarshal([]byte(row.SummaryJson), &review.Summary); err != nil {
			return err
		}
		if row.Status == "accepted" {
			var adopted ProposalAdoption
			if err := json.Unmarshal([]byte(*row.AdoptionReceiptJson), &adopted); err != nil {
				return err
			}
			review.FinalRevision = adopted.Variant.FinalRevision
			review.AnnotationImpact = adopted.AnnotationImpact
			review.AnnotationReview = adopted.AnnotationReview
			review.AnnotationReviewVersion = adopted.AnnotationReviewVersion
			review.BaselineContent = *row.AdoptedBaselineContent
			edits, err := tx.ListAgentFinalDirectEdits(ctx, row.ID)
			if err != nil {
				return err
			}
			for _, edit := range edits {
				review.DirectEdits = append(review.DirectEdits, FinalDirectEdit{FinalRevision: edit.FinalRevision, CreatedAt: agentWireTimestamp(edit.CreatedAt)})
			}
			return nil
		}
		if _, err := proposalVariant(ctx, tx, material); err != nil {
			if !errors.Is(err, reports.ErrSourceRevisionConflict) {
				return err
			}
			review.SourceChanged = true
		}
		preview, err := reports.PreviewFinalImpactInTx(ctx, tx, reports.SaveFinalInput{
			ReportID: row.ReportID, Audience: row.Audience, Content: row.Content,
		})
		if review.SourceChanged && (errors.Is(err, reports.ErrReportNotFound) || errors.Is(err, reports.ErrVariantNotFound)) {
			review.AnnotationImpact = reportannotations.Impact{Review: []reportannotations.ImpactItem{}, Recovered: []reportannotations.ImpactItem{}}
			return nil
		}
		if err != nil {
			return err
		}
		review.FinalRevision = preview.FinalRevision
		review.BaselineContent = preview.BaselineContent
		ledger, _, err := reviewProposalAnnotations(ctx, tx, row, preview.BaselineContent)
		if err != nil {
			return err
		}
		review.AnnotationReview = ledger
		review.AnnotationReviewVersion, err = annotationReviewVersion(ledger)
		review.AnnotationImpact = reportannotations.ProposalImpact(ledger, nil)
		return err
	})
	return review, err
}

func reviewProposalAnnotations(ctx context.Context, tx *db.Queries, row db.AgentFinalProposal, baseline string) ([]reportannotations.ProposalAnnotation, []reportannotations.Handling, error) {
	var actions []reportannotations.Handling
	if err := json.Unmarshal([]byte(row.AnnotationHandlingJson), &actions); err != nil {
		return nil, nil, err
	}
	ledger, err := reportannotations.ReviewProposalAnnotations(ctx, tx, row.VariantID, baseline, row.Content, actions)
	return ledger, actions, err
}

func annotationReviewVersion(ledger []reportannotations.ProposalAnnotation) (string, error) {
	if len(ledger) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(ledger)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(raw)), nil
}

func (s *Service) AcceptProposal(ctx context.Context, sessionID, proposalID, expectedFinalRevision int64, expectedAnnotationReviewVersion string) (ProposalAdoption, error) {
	var adoption ProposalAdoption
	err := s.queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		legacy, err := tx.LegacyReportGenerationEnabled(ctx)
		if err != nil {
			return err
		}
		if legacy {
			return ErrAgentGenerationPaused
		}

		row, err := tx.GetAgentFinalProposal(ctx, db.GetAgentFinalProposalParams{SessionID: sessionID, ID: proposalID})
		if err != nil {
			return err
		}
		switch row.Status {
		case "accepted":
			if err := json.Unmarshal([]byte(*row.AdoptionReceiptJson), &adoption); err != nil {
				return err
			}
			if adoption.Variant.FinalRevision-1 != expectedFinalRevision || adoption.AnnotationReviewVersion != expectedAnnotationReviewVersion {
				return ErrProposalReviewed
			}
			return nil
		case "rejected":
			return ErrProposalReviewed
		}
		material, err := loadWritingMaterial(ctx, tx, sessionID, row.WritingMaterialID)
		if err != nil {
			return err
		}
		if material.ReportID != row.ReportID || material.Audience != row.Audience ||
			material.SourceRevision != row.SourceRevision || material.VariantID != row.VariantID {
			return errWritingScope
		}
		variant, err := proposalVariant(ctx, tx, material)
		if err != nil {
			return err
		}
		if variant.FinalRevision != expectedFinalRevision {
			return reports.ErrFinalRevisionConflict
		}
		baseline := ""
		if variant.FinalContent != nil {
			baseline = *variant.FinalContent
		}
		ledger, actions, err := reviewProposalAnnotations(ctx, tx, row, baseline)
		if err != nil {
			return err
		}
		version, err := annotationReviewVersion(ledger)
		if err != nil {
			return err
		}
		if version != expectedAnnotationReviewVersion || slices.ContainsFunc(ledger, func(item reportannotations.ProposalAnnotation) bool { return item.Conflict != "" }) {
			return ErrAnnotationReviewConflict
		}
		now := s.now()
		saved, err := reports.SaveFinalInTx(ctx, tx, reports.SaveFinalInput{
			ReportID: row.ReportID, Audience: row.Audience, Content: row.Content,
			ExpectedSourceRevision: &row.SourceRevision, ExpectedFinalRevision: &expectedFinalRevision,
			Template: &material.Template, AIStyleKey: &material.Style.Key, UpdatedAt: now.Unix(),
			AdoptedVariantID: row.VariantID, AgentProposalID: &row.ID,
		})
		if err != nil {
			return err
		}
		applied, err := reportannotations.ApplyHandling(ctx, tx, row.VariantID, row.Content, actions, annotationAuthor(row.SessionID, row.TurnID))
		if err != nil {
			return err
		}
		adoption = ProposalAdoption{
			Proposal: proposalRef(row), Variant: saved.Variant, AnnotationImpact: reportannotations.ProposalImpact(ledger, applied),
			AnnotationReview: ledger, AnnotationReviewVersion: version, AnnotationHandling: applied,
		}
		adoption.Proposal.Status = "accepted"
		raw, err := json.Marshal(adoption)
		if err != nil {
			return err
		}
		_, err = tx.AcceptAgentFinalProposal(ctx, db.AcceptAgentFinalProposalParams{
			ID: row.ID, ReviewedAt: ptr(now.Unix()), AdoptedBaselineContent: &saved.BaselineContent, AdoptionReceiptJson: ptr(string(raw)),
		})
		return err
	})
	return adoption, err
}

func (s *Service) RejectProposal(ctx context.Context, sessionID, proposalID int64) (ProposalRef, error) {
	var result ProposalRef
	err := s.queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		row, err := tx.GetAgentFinalProposal(ctx, db.GetAgentFinalProposalParams{SessionID: sessionID, ID: proposalID})
		if err != nil {
			return err
		}
		switch row.Status {
		case "accepted":
			return ErrProposalReviewed
		case "pending":
			row, err = tx.RejectAgentFinalProposal(ctx, db.RejectAgentFinalProposalParams{ID: row.ID, ReviewedAt: ptr(s.now().Unix())})
			if err != nil {
				return err
			}
		}
		result = proposalRef(row)
		return nil
	})
	return result, err
}

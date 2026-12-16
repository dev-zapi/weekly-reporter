package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/reportannotations"
	"github.com/dev-zapi/weekly-reporter/internal/reports"
)

const proposeFinalReport = "propose_final_report"

var finalProposalTool = aiclient.Tool{
	Name:        proposeFinalReport,
	Description: "Submit the complete Markdown candidate and a short summary for user review. Use the exact report, audience and receipt ID in the writing materials. Call this tool once per turn.",
	Parameters: json.RawMessage(`{
	  "type":"object","additionalProperties":false,
	  "required":["reportId","audience","receiptId","content","summary"],
	  "properties":{
	    "reportId":{"type":"integer","minimum":1},
	    "audience":{"type":"string","enum":["leadership","personal"]},
	    "receiptId":{"type":"integer","minimum":1},
	    "content":{"type":"string","minLength":1},
	    "summary":{"type":"array","items":{"type":"string"}}
	  }
	}`),
}

var (
	ErrProposalReviewed = errors.New("The proposal has already been reviewed.")
	errProposalLimit    = errors.New("Only one final proposal is allowed per turn.")
	errWritingScope     = errors.New("Use the writing material receipt for this report and audience.")
	errEmptySourceDraft = errors.New("The selected audience has no source draft to use for a final proposal.")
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
	Content          string                   `json:"content"`
	Summary          []string                 `json:"summary"`
	CreatedAt        int64                    `json:"createdAt"`
	ReviewedAt       *int64                   `json:"reviewedAt,omitempty"`
	WritingMaterial  WritingMaterialReceipt   `json:"writingMaterial"`
	BaselineContent  string                   `json:"baselineContent"`
	FinalRevision    int64                    `json:"finalRevision"`
	SourceChanged    bool                     `json:"sourceChanged"`
	AnnotationImpact reportannotations.Impact `json:"annotationImpact"`
	DirectEdits      []FinalDirectEdit        `json:"directEdits,omitempty"`
}

type FinalDirectEdit struct {
	FinalRevision int64 `json:"finalRevision"`
	CreatedAt     int64 `json:"createdAt"`
}

type ProposalAdoption struct {
	Proposal         ProposalRef              `json:"proposal"`
	Variant          *reports.VariantJSON     `json:"variant"`
	AnnotationImpact reportannotations.Impact `json:"annotationImpact"`
}

type finalProposalInput struct {
	ReportID  int64    `json:"reportId"`
	Audience  string   `json:"audience"`
	ReceiptID int64    `json:"receiptId"`
	Content   string   `json:"content"`
	Summary   []string `json:"summary"`
}

func proposalRef(row db.AgentFinalProposal) ProposalRef {
	return ProposalRef{
		ID: row.ID, SessionID: row.SessionID, TurnID: row.TurnID, ReportID: row.ReportID, Audience: row.Audience,
		SourceRevision: row.SourceRevision, Status: row.Status,
	}
}

func (s *Service) proposeFinal(ctx context.Context, prepared PreparedTurn, turn *Turn, record *ToolRecord, selected *WritingMaterialReceipt, save func(*db.Queries) error) error {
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
	summary, err := json.Marshal(input.Summary)
	if err != nil {
		return err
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
		if err := checkProposalSource(ctx, tx, material); err != nil {
			return err
		}
		row, err := tx.CreateAgentFinalProposal(ctx, db.CreateAgentFinalProposalParams{
			SessionID: prepared.sessionID, TurnID: turn.ID, WritingMaterialID: material.ReceiptID,
			ReportID: material.ReportID, VariantID: material.VariantID, Audience: material.Audience,
			SourceRevision: material.SourceRevision, Content: input.Content, SummaryJson: string(summary), CreatedAt: s.now().UnixMilli(),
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

func checkProposalSource(ctx context.Context, tx *db.Queries, material WritingMaterialReceipt) error {
	variant, err := reports.GetReportVariant(ctx, tx, material.ReportID, material.Audience)
	if err != nil {
		return err
	}
	if variant == nil || material.VariantID != variant.ID || material.SourceRevision != variant.SourceRevision {
		return reports.ErrSourceRevisionConflict
	}
	return nil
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
			ProposalRef: proposalRef(row), Content: row.Content, CreatedAt: row.CreatedAt, ReviewedAt: row.ReviewedAt,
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
			review.BaselineContent = *row.AdoptedBaselineContent
			edits, err := tx.ListAgentFinalDirectEdits(ctx, row.ID)
			if err != nil {
				return err
			}
			for _, edit := range edits {
				review.DirectEdits = append(review.DirectEdits, FinalDirectEdit{FinalRevision: edit.FinalRevision, CreatedAt: edit.CreatedAt * 1_000})
			}
			return nil
		}
		if err := checkProposalSource(ctx, tx, material); err != nil {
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
		review.AnnotationImpact = preview.AnnotationImpact
		return nil
	})
	return review, err
}

func (s *Service) AcceptProposal(ctx context.Context, sessionID, proposalID, expectedFinalRevision int64) (ProposalAdoption, error) {
	var adoption ProposalAdoption
	err := s.queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		row, err := tx.GetAgentFinalProposal(ctx, db.GetAgentFinalProposalParams{SessionID: sessionID, ID: proposalID})
		if err != nil {
			return err
		}
		switch row.Status {
		case "accepted":
			if err := json.Unmarshal([]byte(*row.AdoptionReceiptJson), &adoption); err != nil {
				return err
			}
			if adoption.Variant.FinalRevision-1 != expectedFinalRevision {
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
		adoption = ProposalAdoption{Proposal: proposalRef(row), Variant: saved.Variant, AnnotationImpact: saved.AnnotationImpact}
		adoption.Proposal.Status = "accepted"
		raw, err := json.Marshal(adoption)
		if err != nil {
			return err
		}
		_, err = tx.AcceptAgentFinalProposal(ctx, db.AcceptAgentFinalProposalParams{
			ID: row.ID, ReviewedAt: ptr(now.UnixMilli()), AdoptedBaselineContent: &saved.BaselineContent, AdoptionReceiptJson: ptr(string(raw)),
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
			row, err = tx.RejectAgentFinalProposal(ctx, db.RejectAgentFinalProposalParams{ID: row.ID, ReviewedAt: ptr(s.now().UnixMilli())})
			if err != nil {
				return err
			}
		}
		result = proposalRef(row)
		return nil
	})
	return result, err
}

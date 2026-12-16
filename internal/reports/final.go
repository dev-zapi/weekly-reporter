package reports

import (
	"context"
	"database/sql"
	"errors"

	"github.com/dev-zapi/weekly-reporter/internal/db"
)

var (
	ErrReportNotFound         = errors.New("report not found")
	ErrVariantNotFound        = errors.New("report variant not found")
	ErrSourceRevisionConflict = errors.New("source draft revision changed")
	ErrFinalRevisionConflict  = errors.New("final revision changed")
)

type SaveFinalInput struct {
	ReportID               int64
	Audience               string
	Content                string
	ExpectedSourceRevision *int64
	ExpectedFinalRevision  *int64
	Template               *TemplateSelection
	AIStyleKey             *string
	UpdatedAt              int64
}

type SavedFinal struct {
	Variant      *VariantJSON
	LegacyReport *ReportJSON
}

// SaveFinal saves an audience's final and any legacy session side effects atomically.
func SaveFinal(ctx context.Context, queries *db.Queries, input SaveFinalInput) (SavedFinal, error) {
	var result SavedFinal
	err := queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		existing, err := GetReportVariant(ctx, tx, input.ReportID, input.Audience)
		if err != nil {
			return err
		}
		if existing == nil {
			if input.Audience != "personal" {
				return ErrVariantNotFound
			}
			report, err := tx.GetReportForReportRoutes(ctx, input.ReportID)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrReportNotFound
			}
			if err != nil {
				return err
			}
			if input.ExpectedFinalRevision != nil && *input.ExpectedFinalRevision != report.LegacyFinalRevision {
				return ErrFinalRevisionConflict
			}
			updated, err := tx.UpdateReportLegacyFinal(ctx, db.UpdateReportLegacyFinalParams{
				ID: input.ReportID, Content: input.Content, UpdatedAt: input.UpdatedAt,
			})
			if err != nil {
				return err
			}
			legacy := ReportToJSON(updated)
			result.LegacyReport = &legacy
			return nil
		}

		if input.ExpectedSourceRevision != nil && *input.ExpectedSourceRevision != existing.SourceRevision {
			return ErrSourceRevisionConflict
		}
		if input.ExpectedFinalRevision != nil && *input.ExpectedFinalRevision != existing.FinalRevision {
			return ErrFinalRevisionConflict
		}

		params := db.WriteReportVariantFinalParams{
			ID:           existing.ID,
			FinalContent: &input.Content,
			AiStyle:      input.AIStyleKey,
			UpdatedAt:    input.UpdatedAt,
		}
		if input.Template != nil {
			params.TemplateID = &input.Template.ID
			params.TemplateName = &input.Template.Name
			params.TemplateContent = &input.Template.Content
		}
		if _, err := tx.WriteReportVariantFinal(ctx, params); err != nil {
			return err
		}
		if input.Audience == "personal" {
			if _, err := tx.UpdateReportContentForReportRoutes(ctx, db.UpdateReportContentForReportRoutesParams{
				ID: input.ReportID, Content: input.Content, UpdatedAt: input.UpdatedAt,
			}); err != nil {
				return err
			}
		}
		if existing.AcceptedProposalID != nil {
			if err := recordDirectEditAfterAcceptedProposal(ctx, tx, input, *existing.AcceptedProposalID); err != nil {
				return err
			}
		}
		result.Variant, err = GetReportVariant(ctx, tx, input.ReportID, input.Audience)
		return err
	})
	return result, err
}

// recordDirectEditAfterAcceptedProposal appends the edit to the accepted
// proposal's session and updates its comparison baseline.
func recordDirectEditAfterAcceptedProposal(
	ctx context.Context,
	tx *db.Queries,
	input SaveFinalInput,
	acceptedProposalID int64,
) error {
	proposals, err := tx.ListGenerationProposalsForReportRoutes(ctx, db.ListGenerationProposalsForReportRoutesParams{
		IDFilter:      1,
		ID:            acceptedProposalID,
		SessionFilter: 0,
	})
	if err != nil || len(proposals) == 0 {
		return err
	}
	session, err := tx.GetGenerationSessionForReportRoutes(ctx, db.GetGenerationSessionForReportRoutesParams{
		ID:       proposals[0].SessionID,
		ReportID: input.ReportID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	sequence, err := tx.GetLatestGenerationMessageSequenceForReportRoutes(ctx, session.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	message := "会话基线后的用户编辑。"
	data := `{"event":"direct-final-edit","variant":"` + input.Audience + `"}`
	if err := tx.InsertGenerationMessagePartForReportRoutes(ctx, db.InsertGenerationMessagePartForReportRoutesParams{
		SessionID: session.ID,
		Sequence:  sequence + 1,
		Role:      "application",
		PartType:  "text",
		Content:   &message,
		Data:      &data,
		CreatedAt: input.UpdatedAt,
	}); err != nil {
		return err
	}

	return tx.UpdateGenerationSessionBaselineForReportRoutes(ctx, db.UpdateGenerationSessionBaselineForReportRoutesParams{
		BaselineFinalContent: &input.Content,
		UpdatedAt:            input.UpdatedAt,
		ID:                   session.ID,
	})
}

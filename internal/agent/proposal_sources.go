package agent

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/dev-zapi/weekly-reporter/internal/db"
)

type FinalSource struct {
	Kind           string `json:"kind"`
	ProposalID     int64  `json:"proposalId"`
	SessionID      int64  `json:"sessionId"`
	SourceRevision int64  `json:"sourceRevision"`
	AdoptedAt      int64  `json:"adoptedAt"`
}

type LegacyFinalSource struct {
	FinalSource
	Content         string          `json:"content"`
	BaselineContent *string         `json:"baselineContent"`
	Summary         json.RawMessage `json:"summary"`
	TemplateName    string          `json:"templateName"`
	StyleKey        string          `json:"styleKey"`
}

func (s *Service) FinalSources(ctx context.Context, reportID int64, audience string) ([]FinalSource, error) {
	sources := []FinalSource{}
	err := s.queries.InTx(ctx, func(tx *db.Queries) error {
		if _, err := tx.GetReportForReportRoutes(ctx, reportID); err != nil {
			return err
		}
		agentRows, err := tx.ListAdoptedAgentFinalProposals(ctx, db.ListAdoptedAgentFinalProposalsParams{ReportID: reportID, Audience: audience})
		if err != nil {
			return err
		}
		legacyRows, err := tx.ListAdoptedLegacyFinalProposals(ctx, db.ListAdoptedLegacyFinalProposalsParams{ReportID: reportID, Variant: audience})
		if err != nil {
			return err
		}
		for _, row := range agentRows {
			sources = append(sources, finalSource("agent", row.ID, row.SessionID, row.SourceRevision, row.ReviewedAt))
		}
		for _, row := range legacyRows {
			sources = append(sources, finalSource("legacy", row.ID, row.SessionID, row.SourceRevision, row.AcceptedAt))
		}
		sort.SliceStable(sources, func(i, j int) bool { return sources[i].AdoptedAt > sources[j].AdoptedAt })
		return nil
	})
	return sources, err
}

func (s *Service) LegacyFinalSource(ctx context.Context, reportID int64, audience string, proposalID int64) (LegacyFinalSource, error) {
	row, err := s.queries.GetAdoptedLegacyFinalProposal(ctx, db.GetAdoptedLegacyFinalProposalParams{
		ReportID: reportID, Variant: audience, ID: proposalID,
	})
	if err != nil {
		return LegacyFinalSource{}, err
	}
	return LegacyFinalSource{
		FinalSource: finalSource("legacy", row.ID, row.SessionID, row.SourceRevision, row.AcceptedAt),
		Content:     row.Content, BaselineContent: row.BaselineContent, Summary: row.Summary, TemplateName: row.TemplateName, StyleKey: row.AiStyleKey,
	}, nil
}

func finalSource(kind string, proposalID, sessionID, sourceRevision int64, adoptedAt *int64) FinalSource {
	source := FinalSource{Kind: kind, ProposalID: proposalID, SessionID: sessionID, SourceRevision: sourceRevision}
	if adoptedAt != nil {
		source.AdoptedAt = *adoptedAt
		if kind == "legacy" {
			source.AdoptedAt *= 1_000
		}
	}
	return source
}

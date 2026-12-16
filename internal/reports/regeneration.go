package reports

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/template"
)

type RegeneratedVariant struct {
	PreviewVariant
	ID                     int64
	PreviousSourceDraft    string
	PreviousSourceRevision int64
	PreviousFinalStatus    string
	FinalStatus            string
	FinalContent           *string
	FinalRevision          int64
}

type sourceRegeneration struct {
	revision      int64
	variants      []RegeneratedVariant
	personalDraft string
	events        []db.ListRawEventsBetweenForReportRoutesRow
	scopes        map[int64]template.ProjectScope
}

func prepareSourceRegeneration(ctx context.Context, tx *db.Queries, reportID int64) (sourceRegeneration, error) {
	report, err := tx.GetReportForReportRoutes(ctx, reportID)
	if err != nil {
		return sourceRegeneration{}, err
	}
	// Reports store date-only week keys. Regeneration uses UTC as specified in ADR-0032.
	events, scopes, err := collectSourceDraftInputs(ctx, tx, report.WeekStart, report.WeekEnd, time.UTC, time.UTC)
	if err != nil {
		return sourceRegeneration{}, err
	}
	draftEvents, err := draftEventsFromRows(events)
	if err != nil {
		return sourceRegeneration{}, err
	}
	drafts := VariantSourceDrafts(draftEvents, scopes)
	current, err := tx.ListReportVariantsForReportRoutes(ctx, db.ListReportVariantsForReportRoutesParams{
		IDFilter: int64(0), ReportFilter: int64(1), ReportID: reportID,
	})
	if err != nil {
		return sourceRegeneration{}, err
	}
	var latestRevision int64
	for _, variant := range current {
		latestRevision = max(latestRevision, variant.SourceRevision)
	}
	plan := sourceRegeneration{
		revision: latestRevision + 1, events: events, scopes: scopes, personalDraft: drafts.Personal,
	}
	for _, audience := range AudienceVariants {
		next := RegeneratedVariant{
			PreviewVariant:      PreviewVariant{Variant: audience, SourceDraft: draftFor(drafts, audience)},
			PreviousFinalStatus: "none", FinalStatus: "none",
		}
		if existing := findVariantRow(current, audience); existing != nil {
			next.ID = existing.ID
			next.PreviousSourceDraft, next.PreviousSourceRevision = existing.SourceDraft, existing.SourceRevision
			next.PreviousFinalStatus, next.FinalRevision = existing.FinalStatus, existing.FinalRevision
			next.FinalContent = existing.FinalContent
		} else if audience == "personal" {
			next.FinalRevision = report.LegacyFinalRevision
			if report.Content != "" && report.LegacyFinalRevision > 0 {
				next.FinalContent, next.PreviousFinalStatus = &report.Content, "current"
			}
		}
		if next.FinalContent != nil && *next.FinalContent != "" {
			next.FinalStatus = "stale"
		}
		if next.FinalStatus != next.PreviousFinalStatus {
			next.FinalRevision++
		}
		plan.variants = append(plan.variants, next)
	}
	return plan, nil
}

func PreviewSourceRegeneration(ctx context.Context, tx *db.Queries, reportID int64) ([]RegeneratedVariant, int64, error) {
	plan, err := prepareSourceRegeneration(ctx, tx, reportID)
	return plan.variants, plan.revision, err
}

// RegenerateSourceDrafts refreshes both source drafts and transitions existing finals to stale.
func RegenerateSourceDrafts(ctx context.Context, queries *db.Queries, reportID int64, now int64) (*ReportBundle, error) {
	var bundle *ReportBundle
	err := queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		plan, err := prepareSourceRegeneration(ctx, tx, reportID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, event := range plan.events {
			facts, err := metadataSourceFacts(event.Metadata)
			if err != nil {
				return err
			}
			classification := ClassifyEventForVariants(facts, plan.scopes)
			if err := tx.InsertReportSnapshotForReportRoutes(ctx, db.InsertReportSnapshotForReportRoutesParams{
				ReportID:           reportID,
				RawEventID:         &event.ID,
				EventTime:          event.EventTime,
				Source:             event.Source,
				Content:            event.Content,
				Metadata:           metadataPointer(event.Metadata),
				ProjectScope:       scopeString(classification.ProjectScope),
				LeadershipIncluded: boolToInt(classification.LeadershipIncluded),
				PersonalIncluded:   boolToInt(classification.PersonalIncluded),
				SourceRevision:     plan.revision,
				CreatedAt:          now,
			}); err != nil {
				return err
			}
		}

		for _, variant := range plan.variants {
			if variant.ID != 0 {
				if err := tx.UpdateReportVariantSourceForReportRoutes(ctx, db.UpdateReportVariantSourceForReportRoutesParams{
					SourceDraft: variant.SourceDraft, SourceRevision: plan.revision, FinalStatus: variant.FinalStatus,
					FinalRevision: variant.FinalRevision, UpdatedAt: now, ID: variant.ID,
				}); err != nil {
					return err
				}
				continue
			}
			variantID, err := tx.InsertReportVariantForReportRoutes(ctx, db.InsertReportVariantForReportRoutesParams{
				ReportID: reportID, Variant: variant.Variant, SourceDraft: variant.SourceDraft,
				FinalContent: variant.FinalContent, FinalStatus: variant.FinalStatus,
				FinalRevision: variant.FinalRevision, SourceRevision: plan.revision, CreatedAt: now, UpdatedAt: now,
			})
			if err != nil {
				return err
			}
			if variant.Variant == "personal" {
				if err := tx.TransferReportAnnotationScope(ctx, db.TransferReportAnnotationScopeParams{
					ToVariantID: variantID, FromVariantID: -reportID,
				}); err != nil {
					return err
				}
			}
		}

		_, err = tx.UpdateReportContentForReportRoutes(ctx, db.UpdateReportContentForReportRoutesParams{
			Content:   plan.personalDraft,
			UpdatedAt: now,
			ID:        reportID,
		})
		if err != nil {
			return err
		}
		bundle, err = GetReportBundle(ctx, tx, reportID)
		return err
	})
	return bundle, err
}

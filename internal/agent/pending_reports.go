package agent

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/reports"
)

func previewReportCreate(ctx context.Context, tx *db.Queries, raw json.RawMessage) (pendingPreview, error) {
	var params reportCreateParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return pendingPreview{}, err
	}
	start, end, err := params.parse()
	if err != nil {
		return pendingPreview{}, err
	}
	drafts, err := reports.PreviewReportSourceDrafts(ctx, tx, start.Key, end.Key, start.Location, end.Location)
	if err != nil {
		return pendingPreview{}, err
	}
	diff := []ChangeDiff{{Field: "Title", After: params.Title}, {Field: "Week", After: start.Key + " to " + end.Key}}
	for _, draft := range drafts {
		diff = append(diff, ChangeDiff{Target: draft.Variant, Field: "Source draft", After: draftExcerpt(draft.SourceDraft)})
	}
	return pendingPreview{Target: "New weekly report", Before: drafts, Diff: diff}, nil
}

func applyReportCreate(ctx context.Context, tx *db.Queries, raw json.RawMessage, now time.Time) (any, error) {
	var params reportCreateParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, err
	}
	start, end, err := params.parse()
	if err != nil {
		return nil, err
	}
	report, err := createReport(ctx, tx, params.Title, start, end, now.Unix())
	if err != nil {
		return nil, err
	}
	return summarizeReport(report.Report), nil
}

func previewReportUpdate(ctx context.Context, tx *db.Queries, raw json.RawMessage) (pendingPreview, error) {
	var params reportUpdateParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return pendingPreview{}, err
	}
	report, err := tx.GetReportForReportRoutes(ctx, params.ID)
	if err != nil {
		return pendingPreview{}, err
	}
	return pendingPreview{
		Target: reportLabel(report.ID, report.Title), Before: report.Title,
		Diff: []ChangeDiff{{Field: "Title", Before: report.Title, After: params.Title}},
	}, nil
}

func applyReportUpdate(ctx context.Context, tx *db.Queries, raw json.RawMessage, now time.Time) (any, error) {
	var params reportUpdateParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, err
	}
	report, err := reports.UpdateTitle(ctx, tx, params.ID, params.Title, now.Unix())
	return summarizeReport(report), err
}

func previewReportDelete(ctx context.Context, tx *db.Queries, raw json.RawMessage) (pendingPreview, error) {
	var params reportIDParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return pendingPreview{}, err
	}
	if err := reports.CheckDeletable(ctx, tx, params.ID); err != nil {
		if errors.Is(err, reports.ErrAcceptedReportAuditRequired) {
			return pendingPreview{}, fmt.Errorf("%w: %s", errPendingTarget, err)
		}
		return pendingPreview{}, err
	}
	bundle, err := reports.GetReportBundle(ctx, tx, params.ID)
	if err != nil {
		return pendingPreview{}, err
	}
	if bundle == nil {
		return pendingPreview{}, sql.ErrNoRows
	}
	dependencies, err := tx.ListReportDeletionDependencies(ctx, params.ID)
	if err != nil {
		return pendingPreview{}, err
	}
	counts := make(map[string]int)
	for _, row := range dependencies {
		counts[row.Kind]++
	}
	diff := []ChangeDiff{
		{Field: "Title", Before: bundle.Report.Title},
		{Field: "Week", Before: bundle.Report.WeekStart + " to " + bundle.Report.WeekEnd},
		{Field: "Audience versions", Before: len(bundle.Variants)},
		{Field: "Source snapshots", Before: counts["source_snapshot"]},
		{Field: "Annotation threads", Before: counts["annotation"]},
		{Field: "Generation sessions", Before: counts["generation_session"]},
	}
	return pendingPreview{
		Target: reportLabel(params.ID, bundle.Report.Title),
		Before: struct {
			Bundle       *reports.ReportBundle
			LegacyFinal  int64
			Dependencies []db.ListReportDeletionDependenciesRow
		}{bundle, bundle.Report.LegacyFinalRevision, dependencies},
		Diff: diff,
	}, nil
}

func applyReportDelete(ctx context.Context, tx *db.Queries, raw json.RawMessage, _ time.Time) (any, error) {
	var params reportIDParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, err
	}
	if err := reports.Delete(ctx, tx, params.ID); err != nil {
		return nil, err
	}
	return struct {
		ID      int64 `json:"id"`
		Deleted bool  `json:"deleted"`
	}{params.ID, true}, nil
}

func previewSourceRegeneration(ctx context.Context, tx *db.Queries, raw json.RawMessage) (pendingPreview, error) {
	var params reportIDParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return pendingPreview{}, err
	}
	bundle, err := reports.GetReportBundle(ctx, tx, params.ID)
	if err != nil {
		return pendingPreview{}, err
	}
	if bundle == nil {
		return pendingPreview{}, sql.ErrNoRows
	}
	// Match the existing HTTP regeneration window for stored date-only weeks.
	drafts, err := reports.PreviewReportSourceDrafts(ctx, tx, bundle.Report.WeekStart, bundle.Report.WeekEnd, time.UTC, time.UTC)
	if err != nil {
		return pendingPreview{}, err
	}
	revision := int64(0)
	for _, variant := range bundle.Variants {
		revision = max(revision, variant.SourceRevision)
	}
	diff := make([]ChangeDiff, 0, len(drafts)*3)
	for _, draft := range drafts {
		before, status, nextStatus := "", "none", "none"
		var beforeRevision int64
		if draft.Variant == "personal" && bundle.Report.LegacyFinalRevision > 0 && bundle.Report.Content != "" {
			status, nextStatus = "current", "stale"
		}
		for _, variant := range bundle.Variants {
			if variant.Variant == draft.Variant {
				before, status, nextStatus = variant.SourceDraft, variant.FinalStatus, "none"
				beforeRevision = variant.SourceRevision
				if variant.FinalContent != nil && *variant.FinalContent != "" {
					nextStatus = "stale"
				}
				break
			}
		}
		diff = append(diff,
			ChangeDiff{Target: draft.Variant, Field: "Source revision", Before: beforeRevision, After: revision + 1},
			ChangeDiff{Target: draft.Variant, Field: "Source draft", Before: draftExcerpt(before), After: draftExcerpt(draft.SourceDraft)},
		)
		if status != nextStatus {
			diff = append(diff, ChangeDiff{Target: draft.Variant, Field: "Final status", Before: status, After: nextStatus})
		}
	}
	return pendingPreview{
		Target: reportLabel(params.ID, bundle.Report.Title),
		Before: struct {
			Bundle      *reports.ReportBundle
			LegacyFinal int64
			Drafts      []reports.PreviewVariant
		}{bundle, bundle.Report.LegacyFinalRevision, drafts},
		Diff: diff,
	}, nil
}

func applySourceRegeneration(ctx context.Context, tx *db.Queries, raw json.RawMessage, now time.Time) (any, error) {
	var params reportIDParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, err
	}
	bundle, err := reports.RegenerateSourceDrafts(ctx, tx, params.ID, now.Unix())
	if err != nil {
		return nil, err
	}
	if bundle == nil {
		return nil, sql.ErrNoRows
	}
	revisions := make(map[string]int64, len(bundle.Variants))
	for _, variant := range bundle.Variants {
		revisions[variant.Variant] = variant.SourceRevision
	}
	return struct {
		ID        int64            `json:"id"`
		Revisions map[string]int64 `json:"sourceRevisions"`
	}{params.ID, revisions}, nil
}

func reportLabel(id int64, title string) string {
	title, _ = excerpt(title, 300)
	return fmt.Sprintf("Report #%d · %s", id, title)
}

func draftExcerpt(draft string) string {
	text, truncated := excerpt(draft, 1500)
	if truncated {
		text += "…"
	}
	return text
}

type createdReportReceipt struct {
	reportSummary
	Fingerprint string `json:"fingerprint"`
}

func reportFingerprint(bundle reports.CreatedReport) (string, error) {
	raw, err := json.Marshal(bundle)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(raw)), nil
}

func reportAppendResult(created reports.CreatedReport) (createdReportReceipt, error) {
	fingerprint, err := reportFingerprint(created)
	return createdReportReceipt{summarizeReport(created.Report), fingerprint}, err
}

func undoReportAppend(ctx context.Context, tx *db.Queries, row db.AgentWriteReceipt) error {
	var receipt createdReportReceipt
	if err := json.Unmarshal([]byte(row.ResultJson), &receipt); err != nil {
		return err
	}
	bundle, err := reports.GetReportBundle(ctx, tx, row.ResourceID)
	if err != nil {
		return err
	}
	if bundle == nil || bundle.Report.LegacyFinalRevision != 0 {
		return ErrUndoConflict
	}
	fingerprint, err := reportFingerprint(reports.CreatedReport(*bundle))
	if err != nil {
		return err
	}
	if fingerprint != receipt.Fingerprint {
		return ErrUndoConflict
	}
	dependencies, err := tx.ListReportDeletionDependencies(ctx, row.ResourceID)
	if err != nil {
		return err
	}
	for _, dependency := range dependencies {
		if dependency.Kind != "source_snapshot" {
			return ErrUndoConflict
		}
	}
	if count, err := tx.CountAgentWritingMaterialsForReport(ctx, row.ResourceID); err != nil {
		return err
	} else if count != 0 {
		return ErrUndoConflict
	}
	if err := reports.Delete(ctx, tx, row.ResourceID); errors.Is(err, reports.ErrAcceptedReportAuditRequired) {
		return ErrUndoConflict
	} else {
		return err
	}
}

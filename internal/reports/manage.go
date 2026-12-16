package reports

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"strings"

	"github.com/dev-zapi/weekly-reporter/internal/api/jsstr"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

// ReportListItem 是列表的一行：报告字段 + content 覆盖 + variants。
type ReportListItem struct {
	ReportJSON
	Content  string        `json:"content"`
	Variants []VariantJSON `json:"variants"`
}

func List(ctx context.Context, q *db.Queries, limit, offset int64) ([]ReportListItem, int64, error) {
	pageRows, err := q.ListReportsForReportRoutes(ctx, db.ListReportsForReportRoutesParams{
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		return nil, 0, err
	}

	// route.ts 只在当前页非空时才查询变体表，且查询不带 WHERE（全表）。
	variantRows := []db.ListReportVariantsForReportRoutesRow{}
	if len(pageRows) > 0 {
		variantRows, err = q.ListReportVariantsForReportRoutes(ctx, db.ListReportVariantsForReportRoutesParams{
			IDFilter:     int64(0),
			ReportFilter: int64(0),
		})
		if err != nil {
			// route.ts 用 try/catch 吞掉变体查询错误（兼容旧 adapter）。
			log.Printf("GET /api/reports variants error: %v", err)
			variantRows = []db.ListReportVariantsForReportRoutesRow{}
		}
	}

	variantsByReport := make(map[int64][]VariantJSON, len(variantRows))
	for _, variant := range VariantsToJSON(variantRows) {
		variantsByReport[variant.ReportID] = append(variantsByReport[variant.ReportID], variant)
	}

	items := make([]ReportListItem, 0, len(pageRows))
	for _, row := range pageRows {
		report := ReportToJSON(row)
		variants := variantsByReport[row.ID]
		if variants == nil {
			variants = []VariantJSON{}
		}
		content := report.Content
		for _, variant := range variants {
			if variant.Variant != "personal" {
				continue
			}
			if variant.FinalContent != nil {
				content = *variant.FinalContent
			} else {
				// `?? ` 只跳过 null/undefined：sourceDraft 是 NOT NULL 列，
				// 空串也会覆盖 report.content。
				content = variant.SourceDraft
			}
			break
		}
		items = append(items, ReportListItem{ReportJSON: report, Content: content, Variants: variants})
	}

	// total 走全表 COUNT；route.ts 的错误兜底是 allReports.length，但真实库上
	// 两次查询共享同一连接，前一查询成功时这里不会单独失败。
	total, err := q.CountReportsForReportRoutes(ctx)
	if err != nil {
		log.Printf("GET /api/reports count error: %v", err)
		total = int64(len(pageRows))
	}
	return items, total, nil
}

type SearchResultItem struct {
	ReportJSON
	Variants []VariantJSON `json:"variants"`
}

// Search matches report titles and the selected audience's draft or final.
// An empty audience retains the HTTP search across all report content.
func Search(ctx context.Context, q *db.Queries, query, startDate, endDate, audience string) ([]SearchResultItem, error) {
	searchQuery := strings.ToLower(jsstr.Trim(query))
	reportRows, err := q.ListReportsForReportRoutes(ctx, db.ListReportsForReportRoutesParams{
		Limit:  -1,
		Offset: 0,
	})
	if err != nil {
		return nil, err
	}
	variantRows, err := q.ListReportVariantsForReportRoutes(ctx, db.ListReportVariantsForReportRoutesParams{
		IDFilter:     int64(0),
		ReportFilter: int64(0),
	})
	if err != nil {
		return nil, err
	}
	variantsByReport := make(map[int64][]VariantJSON, len(variantRows))
	for _, variant := range VariantsToJSON(variantRows) {
		variantsByReport[variant.ReportID] = append(variantsByReport[variant.ReportID], variant)
	}

	results := make([]SearchResultItem, 0, len(reportRows))
	for _, row := range reportRows {
		report := ReportToJSON(row)
		// 日期过滤是字符串比较（`report.weekStart < startDate`）。
		if startDate != "" && report.WeekStart < startDate {
			continue
		}
		if endDate != "" && report.WeekEnd > endDate {
			continue
		}
		variants := variantsByReport[row.ID]
		if variants == nil {
			variants = []VariantJSON{}
		}
		if searchQuery != "" {
			// `[title, content, ...variants.flatMap(v => [v.sourceDraft, v.finalContent ?? ''])]
			//   .join('\n').toLowerCase()`：finalContent 为 null 时仍占一个空元素。
			parts := make([]string, 0, 2+2*len(variants))
			parts = append(parts, report.Title)
			if audience == "" {
				parts = append(parts, report.Content)
			}
			for _, variant := range variants {
				if audience != "" && variant.Variant != audience {
					continue
				}
				parts = append(parts, variant.SourceDraft)
				if variant.FinalContent != nil {
					parts = append(parts, *variant.FinalContent)
				} else {
					parts = append(parts, "")
				}
			}
			if !strings.Contains(strings.ToLower(strings.Join(parts, "\n")), searchQuery) {
				continue
			}
		}
		results = append(results, SearchResultItem{ReportJSON: report, Variants: variants})
	}
	return results, nil
}

// LegacyVariant 是变体表为空时伪造的个人版变体（route.ts 的兼容分支）。
func LegacyVariant(report ReportJSON) VariantJSON {
	var finalContent *string
	finalStatus := "none"
	if report.Content != "" {
		finalContent = &report.Content
		finalStatus = "current"
	}
	return VariantJSON{
		ID:                        -report.ID,
		ReportID:                  report.ID,
		Variant:                   "personal",
		SourceDraft:               EmptySourceDraft,
		FinalContent:              finalContent,
		FinalStatus:               finalStatus,
		FinalRevision:             report.LegacyFinalRevision,
		TemplateID:                nil,
		TemplateName:              nil,
		TemplateContent:           nil,
		StructureCompletenessRule: json.RawMessage("null"),
		AiStyle:                   report.AiStyleOverride,
		AcceptedProposalID:        nil,
		SourceRevision:            0,
		CreatedAt:                 report.CreatedAt,
		UpdatedAt:                 report.UpdatedAt,
	}
}

func UpdateTitle(ctx context.Context, q *db.Queries, reportID int64, title string, now int64) (ReportJSON, error) {
	updated, err := q.UpdateReportTitleForReportRoutes(ctx, db.UpdateReportTitleForReportRoutesParams{
		Title: jsstr.Trim(title), UpdatedAt: now, ID: reportID,
	})
	return ReportToJSON(updated), err
}

const auditRecordRequiredMessage = "This report contains generation audit records for an accepted final version. Keep the report or archive its sessions first."

var ErrAcceptedReportAuditRequired = errors.New(auditRecordRequiredMessage)

func CheckDeletable(ctx context.Context, tx *db.Queries, reportID int64) error {
	if _, err := tx.GetReportForReportRoutes(ctx, reportID); err != nil {
		return err
	}
	if _, err := tx.GetAcceptedGenerationProposalIDForReportRoutes(ctx, reportID); err == nil {
		return ErrAcceptedReportAuditRequired
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	adopted, err := tx.HasAdoptedAgentProposalForReport(ctx, reportID)
	if err == nil && adopted {
		return ErrAcceptedReportAuditRequired
	}
	return err
}

func Delete(ctx context.Context, q *db.Queries, reportID int64) error {
	return q.InImmediateTx(ctx, func(tx *db.Queries) error {
		if err := CheckDeletable(ctx, tx, reportID); err != nil {
			return err
		}
		if err := tx.DeleteGenerationProposalsByReportForReportRoutes(ctx, reportID); err != nil {
			return err
		}
		if err := tx.DeleteGenerationPlanJudgmentsByReportForReportRoutes(ctx, reportID); err != nil {
			return err
		}
		if err := tx.DeleteGenerationPlanOverridesByReportForReportRoutes(ctx, reportID); err != nil {
			return err
		}
		if err := tx.DeleteGenerationMessagePartsByReportForReportRoutes(ctx, reportID); err != nil {
			return err
		}
		if err := tx.DeleteGenerationTurnsByReportForReportRoutes(ctx, reportID); err != nil {
			return err
		}
		if err := tx.DeleteGenerationSessionsByReportForReportRoutes(ctx, reportID); err != nil {
			return err
		}
		if err := tx.DeleteReportSnapshotsByReportForReportRoutes(ctx, reportID); err != nil {
			return err
		}
		if err := tx.DeleteReportAnnotationsByReport(ctx, reportID); err != nil {
			return err
		}
		if err := tx.DeleteReportAnnotationCountersByReport(ctx, reportID); err != nil {
			return err
		}
		if err := tx.DeleteReportVariantsByReportForReportRoutes(ctx, reportID); err != nil {
			return err
		}
		return tx.DeleteReportForReportRoutes(ctx, reportID)
	})
}

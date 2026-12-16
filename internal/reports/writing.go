package reports

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/dev-zapi/weekly-reporter/internal/api/aiseed"
	"github.com/dev-zapi/weekly-reporter/internal/api/prompts"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

var (
	ErrTemplateNotFound = errors.New("template not found")
	ErrStyleNotFound    = errors.New("AI writing style not found")
)

type WritingInputs struct {
	ReportID         int64             `json:"reportId"`
	Title            string            `json:"title"`
	WeekStart        string            `json:"weekStart"`
	WeekEnd          string            `json:"weekEnd"`
	Audience         string            `json:"audience"`
	VariantID        int64             `json:"variantId"`
	SourceRevision   int64             `json:"sourceRevision"`
	SourceDraft      string            `json:"sourceDraft"`
	EmptySourceDraft bool              `json:"emptySourceDraft"`
	Template         TemplateSelection `json:"template"`
	Style            WritingStyle      `json:"style"`
	GeneratePrompt   string            `json:"generatePrompt"`
}

type WritingStyle struct {
	ID           int64  `json:"id"`
	Key          string `json:"key"`
	Label        string `json:"label"`
	SystemPrompt string `json:"systemPrompt"`
}

func ReadWritingInputs(ctx context.Context, q *db.Queries, reportID int64, audience, templateID, styleKey string) (WritingInputs, error) {
	if !ValidAudience(audience) {
		return WritingInputs{}, ErrVariantNotFound
	}
	report, err := q.GetReportForReportRoutes(ctx, reportID)
	if errors.Is(err, sql.ErrNoRows) {
		return WritingInputs{}, ErrReportNotFound
	}
	if err != nil {
		return WritingInputs{}, err
	}
	variant, err := GetReportVariant(ctx, q, reportID, audience)
	if err != nil {
		return WritingInputs{}, err
	}
	result := WritingInputs{
		ReportID: reportID, Title: report.Title, WeekStart: report.WeekStart, WeekEnd: report.WeekEnd,
		Audience: audience, SourceDraft: EmptySourceDraft, EmptySourceDraft: true,
	}
	var storedStyle string
	if audience == "personal" && variant == nil && report.AiStyleOverride != nil {
		storedStyle = *report.AiStyleOverride
	}
	if variant != nil {
		result.VariantID = variant.ID
		result.SourceRevision = variant.SourceRevision
		result.SourceDraft = variant.SourceDraft
		result.EmptySourceDraft = variant.SourceRevision == 0 || IsEmptySourceDraft(variant.SourceDraft)
		if variant.AiStyle != nil {
			storedStyle = *variant.AiStyle
		}
	}
	explicitTemplate := templateID != ""
	if templateID == "" && variant != nil && variant.TemplateID != nil {
		templateID = *variant.TemplateID
	}
	if templateID == "" {
		templateID = "official-general"
	}
	selected, err := GetTemplateSelection(ctx, q, templateID)
	if err != nil {
		return WritingInputs{}, err
	}
	if selected == nil && !explicitTemplate && variant != nil && variant.TemplateName != nil && variant.TemplateContent != nil {
		selected = &TemplateSelection{ID: templateID, Name: *variant.TemplateName, Content: *variant.TemplateContent}
	}
	if selected == nil {
		return WritingInputs{}, fmt.Errorf("%w: %s", ErrTemplateNotFound, templateID)
	}
	result.Template = *selected

	result.Style, err = resolveWritingStyle(ctx, q, styleKey, storedStyle, selected.AiStyle)
	if err != nil {
		return WritingInputs{}, err
	}
	result.GeneratePrompt, err = prompts.GetGeneratePrompt(ctx, q)
	return result, err
}

func resolveWritingStyle(ctx context.Context, q *db.Queries, chosen, audience, template string) (WritingStyle, error) {
	if err := aiseed.EnsureStyles(ctx, q); err != nil {
		return WritingStyle{}, err
	}
	for _, key := range []string{chosen, audience, template} {
		if key == "" {
			continue
		}
		row, err := prompts.GetStyleByKey(ctx, q, key)
		if err == nil {
			return WritingStyle{ID: row.ID, Key: row.Key, Label: row.Label, SystemPrompt: row.SystemPrompt}, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return WritingStyle{}, err
		}
		if chosen != "" {
			return WritingStyle{}, fmt.Errorf("%w: %s", ErrStyleNotFound, chosen)
		}
	}
	row, err := q.GetDefaultAIStyleForAI(ctx)
	if err == nil {
		return WritingStyle{ID: row.ID, Key: row.Key, Label: row.Label, SystemPrompt: row.SystemPrompt}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return WritingStyle{}, err
	}
	fallback := aiseed.Default()
	return WritingStyle{Key: fallback.Key, Label: fallback.Label, SystemPrompt: fallback.SystemPrompt}, nil
}

func ValidAudience(audience string) bool {
	return audience == "leadership" || audience == "personal"
}

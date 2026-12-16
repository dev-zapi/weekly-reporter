package reportannotations

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"

	"github.com/dev-zapi/weekly-reporter/internal/db"
)

type ProposalAnnotation struct {
	ImpactItem
	Body      string    `json:"body,omitempty"`
	Handling  *Handling `json:"handling,omitempty"`
	NewAnchor *Anchor   `json:"newAnchor,omitempty"`
	NewStatus string    `json:"newStatus,omitempty"`
	Conflict  string    `json:"conflict,omitempty"`
}

func ReviewProposalAnnotations(
	ctx context.Context, q *db.Queries, variantID int64,
	previousMarkdown, candidateMarkdown string, actions []Handling,
) ([]ProposalAnnotation, error) {
	rows, err := q.ListReportAnnotationsForImpact(ctx, variantID)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]Handling, len(actions))
	for _, action := range actions {
		byID[action.AnnotationID] = action
	}
	previous, candidate := BuildBlocks(previousMarkdown), BuildBlocks(candidateMarkdown)
	ledger := make([]ProposalAnnotation, 0, len(rows))
	for _, row := range rows {
		action, handled := byID[row.ID]
		var anchor Anchor
		if err := json.Unmarshal([]byte(row.Anchor), &anchor); err != nil {
			return nil, err
		}
		entry := ProposalAnnotation{
			ImpactItem: compareAnnotation(row, anchor, previous, candidate),
			Body:       row.Body,
		}
		if handled {
			entry.Handling = &action
			entry.NewAnchor, err = prepareHandling(row, candidate, action)
			if err != nil {
				entry.Conflict = err.Error()
			} else {
				if action.resolves() {
					entry.NewStatus = "resolved"
				}
				if entry.NewAnchor != nil {
					entry.After = Resolve(*entry.NewAnchor, candidate)
				}
			}
			delete(byID, row.ID)
		}
		if handled || row.Status == "open" || !sameResolution(entry.Before, entry.After) {
			ledger = append(ledger, entry)
		}
	}
	for _, action := range actions {
		if _, missing := byID[action.AnnotationID]; missing {
			ledger = append(ledger, ProposalAnnotation{
				ImpactItem: ImpactItem{ID: action.AnnotationID},
				Handling:   &action, Conflict: ErrMissingAnnotation.Error(),
			})
		}
	}
	slices.SortStableFunc(ledger, func(a, b ProposalAnnotation) int {
		return cmp.Compare(oldAnchorIndex(a), oldAnchorIndex(b))
	})
	return ledger, nil
}

func oldAnchorIndex(annotation ProposalAnnotation) int {
	if annotation.Number == "" {
		return int(^uint(0) >> 1)
	}
	if annotation.Before.Location != nil {
		return annotation.Before.Block.Index
	}
	return annotation.Anchor.Block.Index
}

// ProposalImpact reports moved, recovered and unresolved anchors in the
// resulting final. The ledger retains all declared operations for review.
func ProposalImpact(ledger []ProposalAnnotation, applied []Annotation) Impact {
	impact := newImpact()
	byID := make(map[int64]Annotation, len(applied))
	for _, annotation := range applied {
		byID[annotation.ID] = annotation
	}
	for _, entry := range ledger {
		if entry.Number == "" {
			continue
		}
		item := entry.ImpactItem
		if annotation, ok := byID[item.ID]; ok {
			item.After = annotation.Resolution
			item.Status = annotation.Status
			item.Revision = annotation.Revision
		} else if entry.NewStatus != "" {
			item.Status = entry.NewStatus
		}
		impact.add(item)
	}
	return impact
}

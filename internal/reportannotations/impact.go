package reportannotations

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/dev-zapi/weekly-reporter/internal/db"
)

type Impact struct {
	Review    []ImpactItem `json:"review"`
	Recovered []ImpactItem `json:"recovered"`
}

type ImpactItem struct {
	ID       int64      `json:"id"`
	Number   string     `json:"number"`
	Revision int64      `json:"revision"`
	Status   string     `json:"status"`
	Anchor   Anchor     `json:"anchor"`
	Before   Resolution `json:"before"`
	After    Resolution `json:"after"`
}

// CompareFinals reads annotations through q so callers can use the exact same
// comparison inside either a read transaction or their final write transaction.
func CompareFinals(ctx context.Context, q *db.Queries, variantID int64, previousMarkdown, candidateMarkdown string) (Impact, error) {
	impact := newImpact()
	if previousMarkdown == candidateMarkdown {
		return impact, nil
	}
	rows, err := q.ListReportAnnotationsForImpact(ctx, variantID)
	if err != nil || len(rows) == 0 {
		return impact, err
	}
	previous, candidate := BuildBlocks(previousMarkdown), BuildBlocks(candidateMarkdown)
	for _, row := range rows {
		var anchor Anchor
		if err := json.Unmarshal([]byte(row.Anchor), &anchor); err != nil {
			return Impact{}, err
		}
		impact.add(compareAnnotation(row, anchor, previous, candidate))
	}
	return impact, nil
}

func newImpact() Impact {
	return Impact{Review: []ImpactItem{}, Recovered: []ImpactItem{}}
}

func compareAnnotation(row db.ReportAnnotation, anchor Anchor, previous, candidate []Block) ImpactItem {
	return ImpactItem{
		ID: row.ID, Number: FormatNumber(row.Number), Revision: row.Revision, Status: row.Status,
		Anchor: anchor, Before: Resolve(anchor, previous), After: Resolve(anchor, candidate),
	}
}

func (impact *Impact) add(item ImpactItem) {
	if sameResolution(item.Before, item.After) {
		return
	}
	if item.After.Location == nil {
		impact.Review = append(impact.Review, item)
	} else {
		impact.Recovered = append(impact.Recovered, item)
	}
}

func sameResolution(a, b Resolution) bool {
	if a.State != b.State || (a.Location == nil) != (b.Location == nil) {
		return false
	}
	if a.Location != nil && !sameLocation(*a.Location, *b.Location) {
		return false
	}
	return slices.EqualFunc(a.Candidates, b.Candidates, sameLocation)
}

func sameLocation(a, b Location) bool {
	return a.Start == b.Start && a.End == b.End && a.Block.Index == b.Block.Index && a.Block.ID == b.Block.ID &&
		sameHeadingPath(a.Block.HeadingPath, b.Block.HeadingPath)
}

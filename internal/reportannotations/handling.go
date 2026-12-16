package reportannotations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/db"
)

var (
	ErrInvalidHandling       = errors.New("Specify one resolve, reanchor, or resolve_and_reanchor action per annotation")
	ErrInvalidFinalRevision  = errors.New("Specify a non-negative expectedFinalRevision")
	ErrFinalRevisionConflict = errors.New("The final changed. Review the current final before re-anchoring")
)

const (
	ResolveAction            = "resolve"
	ReanchorAction           = "reanchor"
	ResolveAndReanchorAction = "resolve_and_reanchor"
)

type Handling struct {
	AnnotationID     int64   `json:"annotationId"`
	ExpectedRevision int64   `json:"expectedRevision"`
	Action           string  `json:"action"`
	Anchor           *Target `json:"anchor,omitempty"`
	Reply            *string `json:"reply,omitempty"`
}

// ApplyHandling applies proposal actions to annotations of the specified audience.
// The caller supplies its final write transaction and propagates errors to roll
// back the final and all annotation actions together.
func ApplyHandling(ctx context.Context, tx *db.Queries, variantID int64, candidateMarkdown string, actions []Handling, author Author) ([]Annotation, error) {
	results := make([]Annotation, 0, len(actions))
	if len(actions) == 0 {
		return results, nil
	}
	blocks := BuildBlocks(candidateMarkdown)
	now := time.Now().Unix()
	seen := make(map[int64]bool, len(actions))
	for _, action := range actions {
		if seen[action.AnnotationID] {
			return nil, ErrInvalidHandling
		}
		seen[action.AnnotationID] = true
		row, err := tx.GetReportAnnotationByID(ctx, db.GetReportAnnotationByIDParams{VariantID: variantID, ID: action.AnnotationID})
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrMissingAnnotation
		}
		if err != nil {
			return nil, err
		}
		updated, err := applyHandling(ctx, tx, row, blocks, action, author, now)
		if err != nil {
			return nil, err
		}
		results = append(results, updated)
	}
	return results, nil
}

func (s Service) Reanchor(ctx context.Context, reportID int64, audience string, number int64, expectedFinalRevision *int64, action Handling, author Author) (Annotation, error) {
	if expectedFinalRevision != nil && *expectedFinalRevision < 0 {
		return Annotation{}, ErrInvalidFinalRevision
	}
	var annotation Annotation
	err := s.Queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		final, row, err := readScopedAnnotation(ctx, tx, reportID, audience, number)
		if err != nil {
			return err
		}
		if expectedFinalRevision != nil && *expectedFinalRevision != final.revision {
			return ErrFinalRevisionConflict
		}
		annotation, err = applyHandling(ctx, tx, row, final.blocks, action, author, time.Now().Unix())
		return err
	})
	return annotation, err
}

func applyHandling(ctx context.Context, tx *db.Queries, row db.ReportAnnotation, blocks []Block, action Handling, author Author, now int64) (Annotation, error) {
	if err := checkRevision(row.Revision, &action.ExpectedRevision); err != nil {
		return Annotation{}, err
	}
	reanchor := action.Action == ReanchorAction || action.Action == ResolveAndReanchorAction
	resolve := action.Action == ResolveAction || action.Action == ResolveAndReanchorAction
	if (!reanchor && !resolve) || (!reanchor && action.Anchor != nil) {
		return Annotation{}, ErrInvalidHandling
	}
	if resolve && row.Status != "open" {
		return Annotation{}, ErrStatusConflict
	}
	status := row.Status
	var anchorJSON *string
	if reanchor {
		if action.Anchor == nil || (action.Anchor.BlockIndex != nil && action.Anchor.BlockID == "") {
			return Annotation{}, ErrInvalidAnchor
		}
		anchor, err := BuildAnchor(blocks, *action.Anchor)
		if err != nil {
			return Annotation{}, err
		}
		encoded, err := json.Marshal(anchor)
		if err != nil {
			return Annotation{}, err
		}
		value := string(encoded)
		anchorJSON = &value
	}
	var reply *string
	if action.Reply != nil {
		body := strings.TrimSpace(*action.Reply)
		if body == "" {
			return Annotation{}, ErrEmptyReply
		}
		reply = &body
	}
	if reanchor {
		if err := appendEntry(ctx, tx, row.ID, "reanchored", nil, author, now); err != nil {
			return Annotation{}, err
		}
	}
	if resolve {
		status = "resolved"
		if err := appendEntry(ctx, tx, row.ID, "resolved", nil, author, now); err != nil {
			return Annotation{}, err
		}
	}
	if reply != nil {
		if err := appendEntry(ctx, tx, row.ID, "reply", reply, author, now); err != nil {
			return Annotation{}, err
		}
	}
	updated, err := tx.UpdateReportAnnotationThread(ctx, db.UpdateReportAnnotationThreadParams{
		ID: row.ID, Status: status, Anchor: anchorJSON, UpdatedAt: now,
	})
	if err != nil {
		return Annotation{}, err
	}
	return readThread(ctx, tx, updated, blocks)
}

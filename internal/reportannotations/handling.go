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
	if err := ValidateHandling(actions); err != nil {
		return nil, err
	}
	blocks := BuildBlocks(candidateMarkdown)
	now := time.Now().Unix()
	for _, action := range actions {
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

// ValidateHandling checks the declared actions before storing a proposal.
func ValidateHandling(actions []Handling) error {
	seen := make(map[int64]bool, len(actions))
	for _, action := range actions {
		if action.AnnotationID < 1 || seen[action.AnnotationID] {
			return ErrInvalidHandling
		}
		seen[action.AnnotationID] = true
		if action.ExpectedRevision < 1 {
			return ErrInvalidRevision
		}
		if err := action.validate(); err != nil {
			return err
		}
	}
	return nil
}

func (action Handling) reanchors() bool {
	return action.Action == ReanchorAction || action.Action == ResolveAndReanchorAction
}

func (action Handling) resolves() bool {
	return action.Action == ResolveAction || action.Action == ResolveAndReanchorAction
}

func (action Handling) validate() error {
	if (!action.reanchors() && !action.resolves()) || (!action.reanchors() && action.Anchor != nil) {
		return ErrInvalidHandling
	}
	if action.reanchors() && (action.Anchor == nil || (action.Anchor.BlockIndex != nil && action.Anchor.BlockID == "")) {
		return ErrInvalidAnchor
	}
	if action.Reply != nil && strings.TrimSpace(*action.Reply) == "" {
		return ErrEmptyReply
	}
	return nil
}

// prepareHandling is shared by review and adoption so the same revision,
// lifecycle and anchor requirements apply to both.
func prepareHandling(row db.ReportAnnotation, blocks []Block, action Handling) (*Anchor, error) {
	if err := checkRevision(row.Revision, &action.ExpectedRevision); err != nil {
		return nil, err
	}
	if err := action.validate(); err != nil {
		return nil, err
	}
	if action.resolves() && row.Status != "open" {
		return nil, ErrStatusConflict
	}
	if action.reanchors() {
		anchor, err := BuildAnchor(blocks, *action.Anchor)
		return &anchor, err
	}
	return nil, nil
}

func applyHandling(ctx context.Context, tx *db.Queries, row db.ReportAnnotation, blocks []Block, action Handling, author Author, now int64) (Annotation, error) {
	anchor, err := prepareHandling(row, blocks, action)
	if err != nil {
		return Annotation{}, err
	}
	status := row.Status
	var anchorJSON *string
	if anchor != nil {
		encoded, err := json.Marshal(anchor)
		if err != nil {
			return Annotation{}, err
		}
		value := string(encoded)
		anchorJSON = &value
		if err := appendEntry(ctx, tx, row.ID, "reanchored", nil, author, now); err != nil {
			return Annotation{}, err
		}
	}
	if action.resolves() {
		status = "resolved"
		if err := appendEntry(ctx, tx, row.ID, "resolved", nil, author, now); err != nil {
			return Annotation{}, err
		}
	}
	if action.Reply != nil {
		body := strings.TrimSpace(*action.Reply)
		if err := appendEntry(ctx, tx, row.ID, "reply", &body, author, now); err != nil {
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

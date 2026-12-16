package reportannotations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/api/events"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

var (
	ErrInvalidAudience   = errors.New("Specify the leadership or personal audience")
	ErrMissingFinal      = errors.New("Final report not found for this audience")
	ErrMissingAnnotation = errors.New("Annotation not found")
	ErrEmptyBody         = errors.New("Enter an annotation")
)

// Author is assigned by the authenticated entry point.
type Author struct {
	Kind      string `json:"kind"`
	Name      string `json:"name,omitempty"`
	SessionID int64  `json:"sessionId,omitempty"`
	TurnID    int64  `json:"turnId,omitempty"`
}

type Annotation struct {
	ID         int64      `json:"id"`
	Number     string     `json:"number"`
	Body       string     `json:"body"`
	Anchor     Anchor     `json:"anchor"`
	Resolution Resolution `json:"resolution"`
	Status     string     `json:"status"`
	Revision   int64      `json:"revision"`
	Author     Author     `json:"author"`
	CreatedAt  string     `json:"createdAt"`
	UpdatedAt  string     `json:"updatedAt"`
	Replies    []Entry    `json:"replies"`
}

type Service struct {
	Queries *db.Queries
}

type finalScope struct {
	variantID int64
	revision  int64
	blocks    []Block
}

func readFinal(ctx context.Context, queries *db.Queries, reportID int64, audience string) (finalScope, error) {
	if audience != "personal" && audience != "leadership" {
		return finalScope{}, ErrInvalidAudience
	}
	report, err := queries.GetReportForReportRoutes(ctx, reportID)
	if errors.Is(err, sql.ErrNoRows) {
		return finalScope{}, ErrMissingFinal
	}
	if err != nil {
		return finalScope{}, err
	}
	variants, err := queries.ListReportVariantsForReportRoutes(ctx, db.ListReportVariantsForReportRoutesParams{IDFilter: int64(0), ReportFilter: int64(1), ReportID: reportID})
	if err != nil {
		return finalScope{}, err
	}
	for _, variant := range variants {
		if variant.Variant != audience {
			continue
		}
		if variant.FinalContent == nil || Normalize(*variant.FinalContent) == "" {
			return finalScope{}, ErrMissingFinal
		}
		return finalScope{variant.ID, variant.FinalRevision, BuildBlocks(*variant.FinalContent)}, nil
	}
	if audience == "personal" && (len(variants) == 0 || report.LegacyFinalRevision > 0) && Normalize(report.Content) != "" {
		// Keep the legacy personal variant's synthetic identity until a real
		// variant is materialized by source regeneration.
		return finalScope{-reportID, report.LegacyFinalRevision, BuildBlocks(report.Content)}, nil
	}
	return finalScope{}, ErrMissingFinal
}

func (s Service) Create(ctx context.Context, reportID int64, audience, body string, target Target, author Author) (Annotation, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return Annotation{}, ErrEmptyBody
	}
	var annotation Annotation
	err := s.Queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		final, err := readFinal(ctx, tx, reportID, audience)
		if err != nil {
			return err
		}
		anchor, err := BuildAnchor(final.blocks, target)
		if err != nil {
			return err
		}
		anchorJSON, err := json.Marshal(anchor)
		if err != nil {
			return err
		}
		authorJSON, err := json.Marshal(author)
		if err != nil {
			return err
		}
		number, err := tx.AllocateReportAnnotationNumber(ctx, db.AllocateReportAnnotationNumberParams{
			VariantID: final.variantID,
			ReportID:  reportID,
		})
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		row, err := tx.InsertReportAnnotation(ctx, db.InsertReportAnnotationParams{
			VariantID: final.variantID, Number: number, Body: body,
			Anchor: string(anchorJSON), Author: string(authorJSON), CreatedAt: now, UpdatedAt: now,
		})
		if err != nil {
			return err
		}
		for _, eventID := range events.ParseReferences(body) {
			if err := tx.InsertReportAnnotationReference(ctx, db.InsertReportAnnotationReferenceParams{
				AnnotationID: row.ID, ReferencedEventID: eventID,
			}); err != nil {
				return err
			}
		}
		annotation, err = toAnnotation(row, final.blocks, nil)
		return err
	})
	return annotation, err
}

func (s Service) List(ctx context.Context, reportID int64, audience, status string) ([]Annotation, error) {
	annotations := []Annotation{}
	err := s.Queries.InTx(ctx, func(tx *db.Queries) error {
		final, err := readFinal(ctx, tx, reportID, audience)
		if err != nil {
			return err
		}
		rows, err := tx.ListReportAnnotations(ctx, db.ListReportAnnotationsParams{VariantID: final.variantID, Status: status})
		if err != nil {
			return err
		}
		for _, row := range rows {
			annotation, err := readThread(ctx, tx, row, final.blocks)
			if err != nil {
				return err
			}
			annotations = append(annotations, annotation)
		}
		return nil
	})
	return annotations, err
}

// ListPage keeps the ledger read separate from thread detail. Offset applies
// after the state filter, so each page advances through matching annotations.
func (s Service) ListPage(ctx context.Context, reportID int64, audience, status, state string, offset, limit int) ([]Annotation, bool, error) {
	annotations := make([]Annotation, 0, limit)
	var more bool
	err := s.Queries.InTx(ctx, func(tx *db.Queries) error {
		final, err := readFinal(ctx, tx, reportID, audience)
		if err != nil {
			return err
		}
		rows, err := tx.ListReportAnnotations(ctx, db.ListReportAnnotationsParams{VariantID: final.variantID, Status: status})
		if err != nil {
			return err
		}
		for _, row := range rows {
			annotation, err := toAnnotation(row, final.blocks, nil)
			if err != nil {
				return err
			}
			if state != "" && annotation.Resolution.State != state {
				continue
			}
			if offset > 0 {
				offset--
				continue
			}
			if len(annotations) >= limit {
				more = true
				break
			}
			annotations = append(annotations, annotation)
		}
		return nil
	})
	return annotations, more, err
}

func (s Service) Get(ctx context.Context, reportID int64, audience string, number int64) (Annotation, error) {
	var annotation Annotation
	err := s.Queries.InTx(ctx, func(tx *db.Queries) error {
		var err error
		annotation, err = GetInTx(ctx, tx, reportID, audience, number)
		return err
	})
	return annotation, err
}

func GetInTx(ctx context.Context, tx *db.Queries, reportID int64, audience string, number int64) (Annotation, error) {
	final, row, err := readScopedAnnotation(ctx, tx, reportID, audience, number)
	if err != nil {
		return Annotation{}, err
	}
	return readThread(ctx, tx, row, final.blocks)
}

func readScopedAnnotation(ctx context.Context, q *db.Queries, reportID int64, audience string, number int64) (finalScope, db.ReportAnnotation, error) {
	final, err := readFinal(ctx, q, reportID, audience)
	if err != nil {
		return finalScope{}, db.ReportAnnotation{}, err
	}
	row, err := q.GetReportAnnotation(ctx, db.GetReportAnnotationParams{VariantID: final.variantID, Number: number})
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrMissingAnnotation
	}
	return final, row, err
}

func readThread(ctx context.Context, q *db.Queries, row db.ReportAnnotation, blocks []Block) (Annotation, error) {
	entries, err := q.ListReportAnnotationEntries(ctx, row.ID)
	if err != nil {
		return Annotation{}, err
	}
	return toAnnotation(row, blocks, entries)
}

func toAnnotation(row db.ReportAnnotation, blocks []Block, entries []db.ReportAnnotationEntry) (Annotation, error) {
	result := Annotation{
		ID:        row.ID,
		Number:    FormatNumber(row.Number),
		Body:      row.Body,
		Status:    row.Status,
		Revision:  row.Revision,
		CreatedAt: annotationTime(row.CreatedAt),
		UpdatedAt: annotationTime(row.UpdatedAt),
		Replies:   make([]Entry, 0, len(entries)),
	}
	if err := json.Unmarshal([]byte(row.Anchor), &result.Anchor); err != nil {
		return Annotation{}, err
	}
	if err := json.Unmarshal([]byte(row.Author), &result.Author); err != nil {
		return Annotation{}, err
	}
	for _, row := range entries {
		entry := Entry{ID: row.ID, Kind: row.Kind, Body: row.Body, CreatedAt: annotationTime(row.CreatedAt)}
		if err := json.Unmarshal([]byte(row.Author), &entry.Author); err != nil {
			return Annotation{}, err
		}
		result.Replies = append(result.Replies, entry)
	}
	result.Resolution = Resolve(result.Anchor, blocks)
	return result, nil
}

func FormatNumber(number int64) string {
	return "A" + strconv.FormatInt(number, 10)
}

func annotationTime(unix int64) string {
	return time.Unix(unix, 0).UTC().Format("2006-01-02T15:04:05.000Z")
}

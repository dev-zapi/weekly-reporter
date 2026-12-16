package reportannotations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/api/events"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

var (
	ErrEmptyReply       = errors.New("Enter a reply")
	ErrInvalidRevision  = errors.New("Specify a positive expectedRevision")
	ErrRevisionConflict = errors.New("The annotation changed. Reload it and try again")
	ErrStatusConflict   = errors.New("The annotation already has this status")
	ErrSystemEntry      = errors.New("System entries cannot be deleted individually")
	ErrMissingReply     = errors.New("Annotation reply not found")
)

// Entry represents a regular reply or an append-only record of an annotation action.
type Entry struct {
	ID        int64   `json:"id"`
	Kind      string  `json:"kind"`
	Body      *string `json:"body,omitempty"`
	Author    Author  `json:"author"`
	CreatedAt string  `json:"createdAt"`
}

type DeleteReceipt struct {
	Number   string `json:"number"`
	Revision int64  `json:"revision"`
	Deleted  bool   `json:"deleted"`
}

func (s Service) Reply(ctx context.Context, reportID int64, audience string, number int64, body string, author Author) (Annotation, error) {
	var annotation Annotation
	err := s.Queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		var err error
		annotation, err = ReplyInTx(ctx, tx, reportID, audience, number, body, author, time.Now().Unix())
		return err
	})
	return annotation, err
}

func ReplyInTx(ctx context.Context, tx *db.Queries, reportID int64, audience string, number int64, body string, author Author, now int64) (Annotation, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return Annotation{}, ErrEmptyReply
	}
	return mutateThreadInTx(ctx, tx, reportID, audience, number, nil, now,
		func(tx *db.Queries, row db.ReportAnnotation, now int64) (string, error) {
			err := appendEntry(ctx, tx, row.ID, "reply", &body, author, now)
			return row.Status, err
		})
}

func (s Service) Resolve(ctx context.Context, reportID int64, audience string, number, expectedRevision int64, author Author) (Annotation, error) {
	return s.changeStatus(ctx, reportID, audience, number, expectedRevision, "resolved", "resolved", author)
}

func (s Service) Reopen(ctx context.Context, reportID int64, audience string, number, expectedRevision int64, author Author) (Annotation, error) {
	return s.changeStatus(ctx, reportID, audience, number, expectedRevision, "open", "reopened", author)
}

func (s Service) changeStatus(ctx context.Context, reportID int64, audience string, number, expectedRevision int64, status, kind string, author Author) (Annotation, error) {
	return s.mutateThread(ctx, reportID, audience, number, &expectedRevision,
		func(tx *db.Queries, row db.ReportAnnotation, now int64) (string, error) {
			if row.Status == status {
				return "", ErrStatusConflict
			}
			return status, appendEntry(ctx, tx, row.ID, kind, nil, author, now)
		})
}

func (s Service) DeleteReply(ctx context.Context, reportID int64, audience string, number, replyID, expectedRevision int64) (Annotation, error) {
	var annotation Annotation
	err := s.Queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		var err error
		annotation, err = DeleteReplyInTx(ctx, tx, reportID, audience, number, replyID, expectedRevision, time.Now().Unix())
		return err
	})
	return annotation, err
}

func DeleteReplyInTx(ctx context.Context, tx *db.Queries, reportID int64, audience string, number, replyID, expectedRevision, now int64) (Annotation, error) {
	return mutateThreadInTx(ctx, tx, reportID, audience, number, &expectedRevision, now,
		func(tx *db.Queries, row db.ReportAnnotation, _ int64) (string, error) {
			entry, err := tx.GetReportAnnotationEntry(ctx, db.GetReportAnnotationEntryParams{ID: replyID, AnnotationID: row.ID})
			if errors.Is(err, sql.ErrNoRows) {
				return "", ErrMissingReply
			}
			if err != nil {
				return "", err
			}
			if entry.Kind != "reply" {
				return "", ErrSystemEntry
			}
			_, err = tx.DeleteReportAnnotationReply(ctx, db.DeleteReportAnnotationReplyParams{ID: replyID, AnnotationID: row.ID})
			return row.Status, err
		})
}

func (s Service) Delete(ctx context.Context, reportID int64, audience string, number, expectedRevision int64) (DeleteReceipt, error) {
	var receipt DeleteReceipt
	err := s.Queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		_, row, err := readScopedAnnotation(ctx, tx, reportID, audience, number)
		if err != nil {
			return err
		}
		if err := checkRevision(row.Revision, &expectedRevision); err != nil {
			return err
		}
		if err := tx.DeleteReportAnnotation(ctx, row.ID); err != nil {
			return err
		}
		receipt = DeleteReceipt{Number: FormatNumber(row.Number), Revision: row.Revision + 1, Deleted: true}
		return nil
	})
	return receipt, err
}

type mutateAnnotationThread func(*db.Queries, db.ReportAnnotation, int64) (string, error)

func (s Service) mutateThread(ctx context.Context, reportID int64, audience string, number int64, expectedRevision *int64, mutate mutateAnnotationThread) (Annotation, error) {
	var annotation Annotation
	err := s.Queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		var err error
		annotation, err = mutateThreadInTx(ctx, tx, reportID, audience, number, expectedRevision, time.Now().Unix(), mutate)
		return err
	})
	return annotation, err
}

func mutateThreadInTx(ctx context.Context, tx *db.Queries, reportID int64, audience string, number int64, expectedRevision *int64, now int64, mutate mutateAnnotationThread) (Annotation, error) {
	final, row, err := readScopedAnnotation(ctx, tx, reportID, audience, number)
	if err != nil {
		return Annotation{}, err
	}
	if err := checkRevision(row.Revision, expectedRevision); err != nil {
		return Annotation{}, err
	}
	status, err := mutate(tx, row, now)
	if err != nil {
		return Annotation{}, err
	}
	row, err = tx.UpdateReportAnnotationThread(ctx, db.UpdateReportAnnotationThreadParams{
		ID: row.ID, Status: status, UpdatedAt: now,
	})
	if err != nil {
		return Annotation{}, err
	}
	return readThread(ctx, tx, row, final.blocks)
}

func checkRevision(current int64, expected *int64) error {
	if expected == nil {
		return nil
	}
	if *expected <= 0 {
		return ErrInvalidRevision
	}
	if *expected != current {
		return ErrRevisionConflict
	}
	return nil
}

func appendEntry(ctx context.Context, tx *db.Queries, annotationID int64, kind string, body *string, author Author, now int64) error {
	authorJSON, err := json.Marshal(author)
	if err != nil {
		return err
	}
	entry, err := tx.InsertReportAnnotationEntry(ctx, db.InsertReportAnnotationEntryParams{
		AnnotationID: annotationID, Kind: kind, Body: body, Author: string(authorJSON), CreatedAt: now,
	})
	if err != nil || body == nil {
		return err
	}
	for _, eventID := range events.ParseReferences(*body) {
		if err := tx.InsertReportAnnotationReplyReference(ctx, db.InsertReportAnnotationReplyReferenceParams{
			ReplyID: entry.ID, ReferencedEventID: eventID,
		}); err != nil {
			return err
		}
	}
	return nil
}

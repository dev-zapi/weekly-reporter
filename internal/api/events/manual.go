package events

import (
	"context"
	"errors"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/api/jsstr"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

var (
	ErrInvalidContent  = errors.New("Content is required")
	ErrNotManual       = errors.New("Cannot delete non-manual event")
	ErrEventReferenced = errors.New("The event is referenced by another record.")
)

func ValidateManualContent(content string) error {
	if jsstr.Trim(content) == "" {
		return ErrInvalidContent
	}
	return nil
}

// CreateManualEvent writes a manual event and its tag and reference indexes together.
func CreateManualEvent(ctx context.Context, queries *db.Queries, content string, eventTime, now time.Time) (Event, error) {
	if err := ValidateManualContent(content); err != nil {
		return Event{}, err
	}
	var event Event
	err := queries.InTx(ctx, func(tx *db.Queries) error {
		row, err := tx.InsertManualRawEvent(ctx, db.InsertManualRawEventParams{
			EventTime: eventTime.Unix(), Content: content, CreatedAt: now.Unix(), UpdatedAt: now.Unix(),
		})
		if err != nil {
			return err
		}
		if err := syncEventTags(ctx, tx, row.ID, parseTags(content)); err != nil {
			return err
		}
		if err := syncEventReferences(ctx, tx, row.ID, ParseReferences(content)); err != nil {
			return err
		}
		if err := syncEventPlanReferences(ctx, tx, row.ID, ParsePlanReferences(content)); err != nil {
			return err
		}
		metadata, err := metadataFromColumn(row.Metadata)
		if err != nil {
			return err
		}
		event = Event{
			ID: row.ID, EventTime: isoFromUnix(row.EventTime), Source: row.Source, Content: row.Content,
			Metadata: metadata, Category: row.Category, IsImportant: boolFromColumn(row.IsImportant),
			CreatedAt: isoFromUnix(row.CreatedAt), UpdatedAt: isoFromUnix(row.UpdatedAt),
		}
		return nil
	})
	return event, err
}

// DeleteManualEvent removes a manual event and its supporting index rows.
// Undo uses the reference guard to preserve any dependent record.
func DeleteManualEvent(ctx context.Context, queries *db.Queries, id int64, protectReferences bool) error {
	return queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		event, err := tx.GetRawEvent(ctx, id)
		if err != nil {
			return err
		}
		if event.Source != "manual" {
			return ErrNotManual
		}
		if protectReferences {
			referenced, err := tx.HasEventUndoReferrers(ctx, id)
			if err != nil {
				return err
			}
			if referenced != 0 {
				return ErrEventReferenced
			}
		}

		if err := tx.DeleteEventTagsByEventID(ctx, id); err != nil {
			return err
		}
		if err := tx.DeleteEventReferencesForEvent(ctx, id); err != nil {
			return err
		}
		if err := tx.DeleteEventPlanReferencesByEventID(ctx, id); err != nil {
			return err
		}
		if err := tx.DeleteCommentReferencesForEvent(ctx, id); err != nil {
			return err
		}
		if err := tx.DeleteAnnotationReferencesForEvent(ctx, id); err != nil {
			return err
		}
		if err := tx.DeleteAnnotationReplyReferencesForEvent(ctx, id); err != nil {
			return err
		}
		return tx.DeleteRawEvent(ctx, id)
	})
}

type EventDetail struct {
	Event
	Tags []string `json:"tags"`
}

func Get(ctx context.Context, queries *db.Queries, id int64) (EventDetail, error) {
	row, err := queries.GetRawEvent(ctx, id)
	if err != nil {
		return EventDetail{}, err
	}
	tags, err := queries.ListEventTagNames(ctx, id)
	if err != nil {
		return EventDetail{}, err
	}
	metadata, err := metadataFromColumn(row.Metadata)
	if err != nil {
		return EventDetail{}, err
	}
	return EventDetail{
		Event: Event{
			ID: row.ID, EventTime: isoFromUnix(row.EventTime), Source: row.Source, Content: row.Content,
			Metadata: metadata, Category: row.Category, IsImportant: boolFromColumn(row.IsImportant),
			CreatedAt: isoFromUnix(row.CreatedAt), UpdatedAt: isoFromUnix(row.UpdatedAt),
		},
		Tags: tags,
	}, nil
}

// Update applies existing event fields and keeps the manual event indexes in sync.
func Update(ctx context.Context, queries *db.Queries, params db.UpdateRawEventParams) (Event, error) {
	if params.Content != nil {
		if err := ValidateManualContent(*params.Content); err != nil {
			return Event{}, err
		}
	}
	var updated Event
	err := queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		row, err := tx.UpdateRawEvent(ctx, params)
		if err != nil {
			return err
		}
		if params.Content != nil && row.Source == "manual" {
			content := *params.Content
			if err := syncEventTags(ctx, tx, row.ID, parseTags(content)); err != nil {
				return err
			}
			if err := syncEventReferences(ctx, tx, row.ID, ParseReferences(content)); err != nil {
				return err
			}
			if err := syncEventPlanReferences(ctx, tx, row.ID, ParsePlanReferences(content)); err != nil {
				return err
			}
		}
		metadata, err := metadataFromColumn(row.Metadata)
		if err != nil {
			return err
		}
		updated = Event{
			ID: row.ID, EventTime: isoFromUnix(row.EventTime), Source: row.Source, Content: row.Content,
			Metadata: metadata, Category: row.Category, IsImportant: boolFromColumn(row.IsImportant),
			CreatedAt: isoFromUnix(row.CreatedAt), UpdatedAt: isoFromUnix(row.UpdatedAt),
		}
		return nil
	})
	return updated, err
}

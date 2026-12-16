package aiseed

import (
	"context"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/db"
)

// EnsureStyles initializes the built-in styles together on a fresh database.
func EnsureStyles(ctx context.Context, q *db.Queries) error {
	count, err := q.CountAIStylesForPromptRoutes(ctx)
	if err != nil || count != 0 {
		return err
	}
	return q.InImmediateTx(ctx, func(tx *db.Queries) error {
		count, err := tx.CountAIStylesForPromptRoutes(ctx)
		if err != nil || count != 0 {
			return err
		}
		now := time.Now().Unix()
		for _, style := range Styles {
			isDefault := int64(0)
			if style.IsDefault {
				isDefault = 1
			}
			if _, err := tx.InsertAIStyleForPromptRoutes(ctx, db.InsertAIStyleForPromptRoutesParams{
				Key: style.Key, Label: style.Label, SystemPrompt: style.SystemPrompt, Temperature: style.Temperature,
				IsDefault: isDefault, CreatedAt: now, UpdatedAt: now,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

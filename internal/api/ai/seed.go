package ai

import (
	"context"
	"log"

	"github.com/dev-zapi/weekly-reporter/internal/api/aiseed"
)

func (d *Deps) ensureSeededStyles(ctx context.Context) {
	if err := aiseed.EnsureStyles(ctx, d.Queries); err != nil {
		log.Printf("seed ai_styles: %v", err)
	}
}

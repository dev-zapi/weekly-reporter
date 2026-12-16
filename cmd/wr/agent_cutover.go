package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/dev-zapi/weekly-reporter/internal/db"
)

// Built from the same schema and migration ledger as wr, wr-rollback serves
// the legacy generation workspace before the first Agent proposal adoption.
var legacyReportGenerationBuild = "false"

type cutoverStatus struct {
	LegacyGeneration        bool  `json:"legacyGeneration"`
	AgentSourceAdopted      bool  `json:"agentSourceAdopted"`
	SharedWriteReceipts     int64 `json:"sharedWriteReceipts"`
	ConfirmedChanges        int64 `json:"confirmedChanges"`
	InvalidatedFinalReviews int64 `json:"invalidatedFinalReviews,omitempty"`
}

var errAgentSourceAlreadyAdopted = errors.New("an Agent proposal has already been adopted; keep the Agent release and fix forward")

func runAgentCutover(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || (args[0] != "status" && args[0] != "rollback" && args[0] != "resume") {
		fmt.Fprintln(stderr, "usage: wr db agent-cutover status|rollback|resume")
		return 2
	}
	status, err := changeAgentCutover(context.Background(), args[0])
	if err == nil {
		err = json.NewEncoder(stdout).Encode(status)
	}
	if err != nil {
		fmt.Fprintf(stderr, "agent cutover: %v\n", err)
		return 1
	}
	return 0
}

func changeAgentCutover(ctx context.Context, operation string) (cutoverStatus, error) {
	var status cutoverStatus
	path, err := databasePath()
	if err != nil {
		return status, err
	}
	conn, err := db.Open(path)
	if err != nil {
		return status, err
	}
	defer conn.Close()

	if err := validateLedger(conn); err != nil {
		return status, fmt.Errorf("migration ledger verification failed: %w", err)
	}
	queries := db.New(conn)
	readOrChange := queries.InImmediateTx
	if operation == "status" {
		readOrChange = queries.InTx
	}
	err = readOrChange(ctx, func(tx *db.Queries) error {
		var err error
		status.LegacyGeneration, err = tx.LegacyReportGenerationEnabled(ctx)
		if err != nil {
			return err
		}
		status.AgentSourceAdopted, err = tx.HasEverAdoptedAgentProposal(ctx)
		if err != nil {
			return err
		}
		status.SharedWriteReceipts, err = tx.CountAgentSharedWriteReceipts(ctx)
		if err != nil {
			return err
		}
		status.ConfirmedChanges, err = tx.CountAgentConfirmedChanges(ctx)
		if err != nil {
			return err
		}

		switch {
		case operation == "rollback":
			if status.AgentSourceAdopted {
				return errAgentSourceAlreadyAdopted
			}
			if !status.LegacyGeneration {
				status.LegacyGeneration = true
				return tx.SetLegacyReportGeneration(ctx, true)
			}
		case operation == "resume" && status.LegacyGeneration:
			// Invalidate every outstanding baseline, including r0 reviews of
			// audiences that did not yet have a final during the rollback.
			reportVariants, err := tx.AdvanceFinalReviewsAfterAgentRollback(ctx)
			if err != nil {
				return err
			}
			legacyFinals, err := tx.AdvanceLegacyFinalReviewsAfterAgentRollback(ctx)
			if err != nil {
				return err
			}
			status.InvalidatedFinalReviews = reportVariants + legacyFinals
			status.LegacyGeneration = false
			return tx.SetLegacyReportGeneration(ctx, false)
		}
		return nil
	})
	return status, err
}

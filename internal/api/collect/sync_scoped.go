package collect

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/api/jsdate"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

type SyncBranchReceipt struct {
	Name         string `json:"name"`
	Status       string `json:"status"`
	CommitsCount int    `json:"commitsCount"`
	EventsCount  int    `json:"eventsCount"`
	Error        string `json:"error,omitempty"`
}

// SyncProgress persists a branch receipt in the same transaction as the events
// and cursor. The stream publishes Completed only after that transaction commits.
type SyncProgress struct {
	Starting  func(name string) error
	Save      func(tx *db.Queries, branch int, result SyncBranchReceipt) error
	Completed func(branch int, result SyncBranchReceipt) error
}

func SyncApprovedSource(ctx context.Context, queries *db.Queries, scope ApprovedSource, prior []SyncBranchReceipt, until time.Time, progress SyncProgress) error {
	if !slices.ContainsFunc(prior, func(branch SyncBranchReceipt) bool { return branch.Status != "success" }) {
		return nil
	}
	sourceError := ""
	if !acquireSourceOperation(scope.SourceID) {
		sourceError = "The collection source is busy."
	} else {
		defer releaseSourceOperation(scope.SourceID)
	}
	var source sourceRecord
	var adapter gitAdapter
	var repoName, localCurrent string
	if sourceError == "" {
		var err error
		source, err = validatedScopedSource(ctx, queries, scope)
		switch {
		case errors.Is(err, sql.ErrNoRows), errors.Is(err, ErrSyncScope):
			sourceError = "The collection source changed. Ask the Agent to prepare a new sync."
		case err != nil:
			return err
		default:
			adapter = getAdapter(source.Type)
			repoName = resolveRepoName(ctx, source)
			if source.Type == "git-local" {
				localCurrent = getCurrentBranch(ctx, source.Config.stringValue(keyOwner))
			}
		}
	}

	for index, branch := range scope.Branches {
		if prior[index].Status == "success" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := progress.Starting(branch.Name); err != nil {
			return err
		}
		receipt := SyncBranchReceipt{Name: branch.Name, Status: "failed", Error: sourceError}
		var commits []gitCommit
		var cursor *string
		if sourceError == "" {
			current, err := validatedScopedSource(ctx, queries, scope)
			switch {
			case errors.Is(err, sql.ErrNoRows), errors.Is(err, ErrSyncScope):
				sourceError = "The collection source changed. Ask the Agent to prepare a new sync."
				receipt.Error = sourceError
			case err != nil:
				return err
			default:
				source = current
			}
		}
		if receipt.Error == "" {
			cursor = syncCursors(source)[branch.CursorKey]
			local := source.Type == "git-local"
			// Refresh the initial checkout only if approved. Its remote commits
			// are read through a temporary ref even if the checkout changes.
			var err error
			commits, err = fetchBranchCommits(ctx, adapter, source.Config, branch.Name, cursor, until, local && branch.Name != localCurrent, local)
			if err != nil {
				receipt.Error = "Could not sync this branch."
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		err := queries.InImmediateTx(ctx, func(tx *db.Queries) error {
			if receipt.Error == "" {
				latest, err := validatedScopedSource(ctx, tx, scope)
				switch {
				case errors.Is(err, sql.ErrNoRows), errors.Is(err, ErrSyncScope):
					sourceError = "The collection source changed. Ask the Agent to prepare a new sync."
					receipt.Error = sourceError
				case err != nil:
					return err
				case !sameCursor(cursor, syncCursors(latest)[branch.CursorKey]):
					receipt.Error = "The branch checkpoint changed. Retry the remaining branches."
				default:
					result, err := saveScopedBranch(ctx, tx, latest, branch, commits, repoName, time.Now())
					if err != nil {
						return err
					}
					receipt = result
				}
			}
			return progress.Save(tx, index, receipt)
		})
		if err != nil {
			return err
		}
		if err := progress.Completed(index, receipt); err != nil {
			return err
		}
	}
	return nil
}

func sameCursor(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

func saveScopedBranch(ctx context.Context, tx *db.Queries, source sourceRecord, branch ScopedBranch, commits []gitCommit, repoName string, now time.Time) (SyncBranchReceipt, error) {
	events := make([]rawEventData, 0, len(commits))
	for _, commit := range commits {
		events = append(events, normalizeLocalCommit(commit, source.Type, repoName, branch.Name, source.ID, source.Name))
	}
	count, err := insertNewEvents(ctx, tx, source.ID, events, now)
	if err != nil {
		return SyncBranchReceipt{}, err
	}

	latest, hasCommits := latestCommitterDate(commits)
	if hasCommits {
		cursor := syncCursors(source)[branch.CursorKey]
		previous, valid := time.Time{}, false
		if cursor != nil {
			previous, valid = parseJSTime(*cursor)
		}
		if !valid || latest.After(previous) {
			source.Config = advanceScopedCursor(source, branch.CursorKey, jsdate.ISOString(latest.UnixMilli()))
		}
	}
	at := unixSeconds(now)
	success := "success"
	err = applySourcePatch(ctx, tx, source.ID, sourcePatch{Config: source.Config, LastSyncAt: &at, LastSyncStatus: &success, UpdatedAt: at})
	return SyncBranchReceipt{Name: branch.Name, Status: "success", CommitsCount: len(commits), EventsCount: count}, err
}

func advanceScopedCursor(source sourceRecord, key, value string) sourceConfig {
	if source.Type == "git-local" && isEmptyBranchConfig(source.Config[keyBranches]) {
		cursors := parseBranchCursors(source.Config[keyBranchCursors])
		for i, cursor := range cursors {
			if cursor.Name == key {
				cursors[i].LastCommitTime = &value
				return source.Config.with(keyBranchCursors, cursors)
			}
		}
		return source.Config.with(keyBranchCursors, append(cursors, branchCursor{Name: key, LastCommitTime: &value}))
	}
	branches := normalizeBranches(source.Config[keyBranches])
	for i, branch := range branches {
		if branch.Name == key {
			branches[i].LastCommitTime = &value
		}
	}
	return source.Config.with(keyBranches, branches)
}

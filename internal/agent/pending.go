package agent

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/db"
)

const maxPendingChanges = 20

var (
	ErrInvalidPendingFilter    = errors.New("Invalid pending change status filter.")
	ErrInvalidPendingSelection = errors.New("Provide one to twenty distinct change IDs and their expected versions.")
	ErrPendingConflict         = errors.New("A change is no longer applicable. Reload the review and ask the Agent to prepare a new change if the underlying data has changed.")
	errPendingLimit            = errors.New("This session already has twenty changes awaiting confirmation.")
)

type ChangeDiff struct {
	Target string `json:"target,omitempty"`
	Field  string `json:"field"`
	Before any    `json:"before"`
	After  any    `json:"after"`
}

type ChangeSource struct {
	TurnID            int64           `json:"turnId"`
	ToolCallID        string          `json:"toolCallId"`
	UsesUntrustedData bool            `json:"usesUntrustedData,omitempty"`
	Evidence          *ChangeEvidence `json:"evidence,omitempty"`
}

type ChangeEvidence struct {
	TurnID     int64  `json:"turnId"`
	ToolCallID string `json:"toolCallId"`
	Operation  string `json:"operation"`
}

type PendingChange struct {
	ID         int64           `json:"id"`
	Operation  string          `json:"operation"`
	Reason     string          `json:"reason"`
	Source     json.RawMessage `json:"source"`
	Target     string          `json:"target"`
	Version    string          `json:"version"`
	Diff       json.RawMessage `json:"diff"`
	Status     string          `json:"status"`
	Result     json.RawMessage `json:"result,omitempty"`
	CreatedAt  int64           `json:"createdAt"`
	ResolvedAt *int64          `json:"resolvedAt,omitempty"`
}

type PendingChangePage struct {
	Changes []PendingChange `json:"changes"`
	Before  *int64          `json:"before,omitempty"`
}

type PendingSelection struct {
	ID              int64  `json:"id"`
	ExpectedVersion string `json:"expectedVersion"`
}

type pendingPreview struct {
	Target string
	Before any
	Diff   []ChangeDiff
}

type pendingOperation struct {
	// Both functions use the provided transaction. Preview returns a stable
	// snapshot of the affected records and guards, including a revision where available.
	preview func(context.Context, *db.Queries, json.RawMessage) (pendingPreview, error)
	apply   func(context.Context, *db.Queries, json.RawMessage, time.Time) (any, error)
}

func pendingChangeFromRow(row db.AgentPendingChange) PendingChange {
	var result json.RawMessage
	if row.ResultJson != nil {
		result = json.RawMessage(*row.ResultJson)
	}
	return PendingChange{
		ID: row.ID, Operation: row.Operation, Reason: row.Reason, Source: json.RawMessage(row.SourceJson),
		Target: row.Target, Version: row.Version, Diff: json.RawMessage(row.DiffJson), Status: row.Status,
		Result: result, CreatedAt: agentWireTimestamp(row.CreatedAt), ResolvedAt: agentWireOptionalTimestamp(row.ResolvedAt),
	}
}

func (preview pendingPreview) version() (string, error) {
	raw, err := json.Marshal(preview)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("v1-sha256:%x", sha256.Sum256(raw)), nil
}

func (s *Service) proposeChange(
	ctx context.Context, sessionID int64, turn *Turn, record *ToolRecord, operation string,
	params any, reason string, evidence *ChangeEvidence, save func(*db.Queries) error,
) error {
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > 2000 {
		record.Error = "A write reason of 1–2000 bytes is required."
		return nil
	}
	spec, ok := pendingOperationFor(operation)
	if !ok {
		return fmt.Errorf("unknown pending change operation %q", operation)
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	source, err := json.Marshal(ChangeSource{TurnID: turn.ID, ToolCallID: record.ID, UsesUntrustedData: evidence != nil, Evidence: evidence})
	if err != nil {
		return err
	}
	var key db.FindAgentPendingChangeParams
	useChange := func(row db.AgentPendingChange) {
		reference := pendingChangeRef(row)
		record.PendingChange = &reference
	}
	err = s.queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		current, err := tx.GetAgentTurn(ctx, db.GetAgentTurnParams{SessionID: sessionID, ID: turn.ID})
		if err != nil {
			return err
		}
		if current.Status != "running" {
			return errAppendStopped
		}
		preview, err := spec.preview(ctx, tx, raw)
		if err != nil {
			return err
		}
		version, err := preview.version()
		if err != nil {
			return err
		}
		key = db.FindAgentPendingChangeParams{TurnID: turn.ID, Operation: operation, ParamsJson: string(raw), Version: version}
		row, err := tx.FindAgentPendingChange(ctx, key)
		if err == nil {
			useChange(row)
			return save(tx)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		count, err := tx.CountSessionAgentPendingChanges(ctx, sessionID)
		if err != nil {
			return err
		}
		if count >= maxPendingChanges {
			return errPendingLimit
		}
		before, err := json.Marshal(preview.Before)
		if err != nil {
			return err
		}
		diff, err := json.Marshal(preview.Diff)
		if err != nil {
			return err
		}
		row, err = tx.CreateAgentPendingChange(ctx, db.CreateAgentPendingChangeParams{
			TurnID: turn.ID, Operation: operation, ParamsJson: string(raw), Reason: reason,
			SourceJson: string(source), Target: preview.Target, Version: version, BeforeJson: string(before),
			DiffJson: string(diff), CreatedAt: s.now().Unix(),
		})
		if err != nil {
			return err
		}
		useChange(row)
		return save(tx)
	})
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, errAppendStopped):
		return err
	case errors.Is(err, errPendingLimit):
		record.ErrorCode = "AGENT_PENDING_LIMIT"
		record.Error = err.Error()
	case errors.Is(err, sql.ErrNoRows):
		record.Error = "The target no longer exists."
	case errors.Is(err, errPendingTarget):
		record.Error = err.Error()
	default:
		record.PendingChange = nil
		if key.Version != "" {
			verifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			row, readErr := s.queries.FindAgentPendingChange(verifyCtx, key)
			if readErr == nil {
				useChange(row)
				return nil
			}
			if !errors.Is(readErr, sql.ErrNoRows) {
				return fmt.Errorf("could not verify proposed change: %w", readErr)
			}
		}
		return err
	}
	return nil
}

func (s *Service) PendingChanges(ctx context.Context, sessionID, before int64, status string) (PendingChangePage, error) {
	page := PendingChangePage{Changes: []PendingChange{}}
	if !validPendingStatus(status, true) {
		return page, ErrInvalidPendingFilter
	}
	if _, err := s.queries.GetAgentSession(ctx, sessionID); err != nil {
		return page, err
	}
	rows, err := s.queries.ListSessionAgentPendingChanges(ctx, db.ListSessionAgentPendingChangesParams{
		SessionID: sessionID, BeforeID: before, StatusFilter: status, PageSize: maxPendingChanges + 1,
	})
	if err != nil {
		return page, err
	}
	if len(rows) > maxPendingChanges {
		rows = rows[:maxPendingChanges]
		page.Before = ptr(rows[len(rows)-1].ID)
	}
	for _, row := range rows {
		page.Changes = append(page.Changes, pendingChangeFromRow(row))
	}
	return page, nil
}

func (s *Service) PendingChange(ctx context.Context, sessionID, id int64) (PendingChange, error) {
	row, err := s.queries.GetSessionAgentPendingChange(ctx, db.GetSessionAgentPendingChangeParams{ID: id, SessionID: sessionID})
	return pendingChangeFromRow(row), err
}

func (s *Service) ConfirmPendingChanges(ctx context.Context, sessionID int64, selection []PendingSelection) ([]PendingChange, error) {
	selection, err := orderPendingSelection(selection, true)
	if err != nil {
		return nil, err
	}

	receipts := make([]PendingChange, 0, len(selection))
	err = s.queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		rows := make([]db.AgentPendingChange, 0, len(selection))
		for _, item := range selection {
			row, err := tx.GetSessionAgentPendingChange(ctx, db.GetSessionAgentPendingChangeParams{ID: item.ID, SessionID: sessionID})
			if err != nil {
				return err
			}
			if row.Version != item.ExpectedVersion || row.Status == "discarded" {
				return ErrPendingConflict
			}
			if row.Operation == syncOperation {
				return ErrSeparateSyncConfirmation
			}
			rows = append(rows, row)
		}
		// The review lists newest changes first. Recheck each prerequisite
		// after applying any earlier changes in that same order.
		var writable bool
		for _, row := range slices.Backward(rows) {
			if row.Status == "confirmed" {
				receipts = append(receipts, pendingChangeFromRow(row))
				continue
			}
			if !writable {
				if err := checkPendingSessionWritable(ctx, tx, sessionID); err != nil {
					return err
				}
				writable = true
			}

			spec, ok := pendingOperationFor(row.Operation)
			if !ok || spec.apply == nil {
				return ErrPendingConflict
			}
			params := json.RawMessage(row.ParamsJson)
			preview, err := spec.preview(ctx, tx, params)
			if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errPendingTarget) {
				return ErrPendingConflict
			}
			if err != nil {
				return err
			}
			version, err := preview.version()
			if err != nil {
				return err
			}
			if row.Version != version {
				return ErrPendingConflict
			}
			now := s.now()
			result, err := spec.apply(ctx, tx, params, now)
			if err != nil {
				return err
			}
			raw, err := json.Marshal(result)
			if err != nil {
				return err
			}
			row, err = tx.ResolveAgentPendingChange(ctx, db.ResolveAgentPendingChangeParams{
				ID: row.ID, Status: "confirmed", ResultJson: ptr(string(raw)), ResolvedAt: ptr(now.Unix()),
			})
			if err != nil {
				return err
			}
			receipts = append(receipts, pendingChangeFromRow(row))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return receipts, nil
}

func orderPendingSelection(selection []PendingSelection, checkVersion bool) ([]PendingSelection, error) {
	if len(selection) == 0 || len(selection) > maxPendingChanges {
		return nil, ErrInvalidPendingSelection
	}
	selection = slices.Clone(selection)
	slices.SortFunc(selection, func(a, b PendingSelection) int {
		return cmp.Compare(a.ID, b.ID)
	})
	for i, item := range selection {
		if item.ID < 1 || (checkVersion && item.ExpectedVersion == "") || (i > 0 && selection[i-1].ID == item.ID) {
			return nil, ErrInvalidPendingSelection
		}
	}

	return selection, nil
}

func (s *Service) DiscardPendingChange(ctx context.Context, sessionID, id int64) (PendingChange, error) {
	receipts, err := s.discardPendingChanges(ctx, sessionID, []PendingSelection{{ID: id}}, false)
	if err != nil {
		return PendingChange{}, err
	}
	return receipts[0], nil
}

func (s *Service) DiscardPendingChanges(ctx context.Context, sessionID int64, selection []PendingSelection) ([]PendingChange, error) {
	return s.discardPendingChanges(ctx, sessionID, selection, true)
}

func (s *Service) discardPendingChanges(ctx context.Context, sessionID int64, selection []PendingSelection, checkVersion bool) ([]PendingChange, error) {
	selection, err := orderPendingSelection(selection, checkVersion)
	if err != nil {
		return nil, err
	}
	receipts := make([]PendingChange, 0, len(selection))
	err = s.queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		var writable bool
		for _, item := range slices.Backward(selection) {
			row, err := tx.GetSessionAgentPendingChange(ctx, db.GetSessionAgentPendingChangeParams{ID: item.ID, SessionID: sessionID})
			if err != nil {
				return err
			}
			if row.Status == "confirmed" || (checkVersion && row.Version != item.ExpectedVersion) {
				return ErrPendingConflict
			}
			if row.Status == "pending" {
				if !writable {
					if err := checkPendingSessionWritable(ctx, tx, sessionID); err != nil {
						return err
					}
					writable = true
				}
				row, err = tx.ResolveAgentPendingChange(ctx, db.ResolveAgentPendingChangeParams{
					ID: row.ID, Status: "discarded", ResolvedAt: ptr(s.now().Unix()),
				})
				if err != nil {
					return err
				}
			}
			receipts = append(receipts, pendingChangeFromRow(row))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return receipts, nil
}

func checkPendingSessionWritable(ctx context.Context, tx *db.Queries, sessionID int64) error {
	session, err := tx.GetAgentSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if session.Archived {
		return ErrArchivedSession
	}
	return requireFinishedSession(ctx, tx, sessionID)
}

type PendingChangeRef struct {
	ID        int64  `json:"id"`
	Operation string `json:"operation"`
	Target    string `json:"target"`
	Version   string `json:"version"`
	Status    string `json:"status"`
}

func pendingChangeRef(row db.AgentPendingChange) PendingChangeRef {
	return PendingChangeRef{ID: row.ID, Operation: row.Operation, Target: row.Target, Version: row.Version, Status: row.Status}
}

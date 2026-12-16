package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/api/collect"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/engine"
)

var ErrSeparateSyncConfirmation = errors.New("Confirm collection sync on its own.")

type SyncReceipt struct {
	ChangeID int64               `json:"changeId"`
	TurnID   int64               `json:"turnId"`
	Until    int64               `json:"until"`
	Status   string              `json:"status"`
	Sources  []SyncSourceReceipt `json:"sources"`
}

type SyncSourceReceipt struct {
	ID       int64                       `json:"sourceId"`
	Name     string                      `json:"name"`
	Branches []collect.SyncBranchReceipt `json:"branches"`
}

type SyncBranchProgress struct {
	SourceID int64 `json:"sourceId"`
	collect.SyncBranchReceipt
}

type PreparedSync struct {
	PreparedTurn
	params  syncParams
	receipt SyncReceipt
}

// PrepareSyncConfirmation handles a standalone sync selection. A repeated
// confirmation replays the last turn. A retry names that turn, so a repeated
// retry also replays the execution it already admitted.
func (s *Service) PrepareSyncConfirmation(ctx context.Context, sessionID int64, selection PendingSelection, retryTurnID int64) (PreparedSync, bool, error) {
	prepared := PreparedSync{PreparedTurn: PreparedTurn{sessionID: sessionID}}
	key := db.GetSessionAgentPendingChangeParams{ID: selection.ID, SessionID: sessionID}
	row, err := s.queries.GetSessionAgentPendingChange(ctx, key)
	if err != nil {
		return prepared, false, err
	}
	if row.Operation != syncOperation {
		return prepared, false, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	err = s.queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		row, err := tx.GetSessionAgentPendingChange(ctx, key)
		if err != nil {
			return err
		}
		if row.Version != selection.ExpectedVersion || row.Status == "discarded" {
			return ErrPendingConflict
		}
		if err := json.Unmarshal([]byte(row.ParamsJson), &prepared.params); err != nil {
			return err
		}

		now := s.now()
		receipt := SyncReceipt{ChangeID: row.ID, Until: now.UnixMilli()}
		if row.Status == "confirmed" {
			if row.ResultJson == nil {
				return errors.New("confirmed sync is missing its receipt")
			}
			if err := json.Unmarshal([]byte(*row.ResultJson), &receipt); err != nil {
				return err
			}
			last, err := tx.GetAgentTurn(ctx, db.GetAgentTurnParams{ID: receipt.TurnID, SessionID: sessionID})
			if err != nil {
				return err
			}
			if retryTurnID != last.ID || last.Status == "running" || receipt.allSucceeded() {
				prepared.Replay = true
				prepared.Turn, err = loadTurn(ctx, tx, last)
				return err
			}
		}
		if err := checkPendingSessionWritable(ctx, tx, sessionID); err != nil {
			return err
		}
		if row.Status == "pending" {
			if retryTurnID != 0 {
				return ErrPendingConflict
			}
			preview, err := previewSync(ctx, tx, json.RawMessage(row.ParamsJson))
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
			for i, source := range prepared.params.Sources {
				snapshot := preview.Before.(syncPreviewBefore).Snapshots[i]
				result := SyncSourceReceipt{ID: source.SourceID, Name: snapshot.Source.Name}
				for _, branch := range source.Branches {
					result.Branches = append(result.Branches, collect.SyncBranchReceipt{Name: branch.Name, Status: "pending"})
				}
				receipt.Sources = append(receipt.Sources, result)
			}
		}

		original, err := tx.GetAgentTurn(ctx, db.GetAgentTurnParams{ID: row.TurnID, SessionID: sessionID})
		if err != nil {
			return err
		}
		message := "Sync approved collection sources"
		if retryTurnID != 0 {
			message = "Retry collection sync"
		}
		session, err := tx.AdvanceAgentSession(ctx, db.AdvanceAgentSessionParams{ID: sessionID, UpdatedAt: now.UnixMilli(), Title: message})
		if err != nil {
			return err
		}
		execution, err := tx.CreateAgentTurn(ctx, db.CreateAgentTurnParams{
			SessionID: sessionID, ExpectedSessionVersion: session.Version - 1,
			ClientSubmissionID: fmt.Sprintf("collect-sync:%d:%d", row.ID, session.Version),
			Message:            message, TimeZone: original.TimeZone, CreatedAt: now.UnixMilli(),
		})
		if err != nil {
			return err
		}
		prepared.Turn, err = turnFromRow(execution)
		if err != nil {
			return err
		}
		receipt.TurnID = execution.ID
		receipt.Status = "running"
		raw, err := json.Marshal(receipt)
		if err != nil {
			return err
		}
		switch row.Status {
		case "pending":
			_, err = tx.ResolveAgentPendingChange(ctx, db.ResolveAgentPendingChangeParams{
				ID: row.ID, Status: "confirmed", ResultJson: ptr(string(raw)), ResolvedAt: ptr(now.UnixMilli()),
			})
		case "confirmed":
			err = updateSyncReceipt(ctx, tx, receipt, string(raw))
		}
		if err != nil {
			return err
		}
		prepared.receipt = receipt
		return prepared.saveSteps(ctx, tx, receipt)
	})
	if err != nil && prepared.receipt.TurnID != 0 {
		// If the write transaction's outcome was interrupted, admit only an
		// execution whose approval, receipt and turn were actually committed.
		verify, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		saved, readErr := s.queries.GetSessionAgentPendingChange(verify, key)
		turn, turnErr := s.queries.GetAgentTurn(verify, db.GetAgentTurnParams{ID: prepared.Turn.ID, SessionID: sessionID})
		cancel()
		var committed SyncReceipt
		if readErr == nil && turnErr == nil && turn.Status == "running" && turn.ClientSubmissionID == prepared.Turn.ClientSubmissionID &&
			saved.ResultJson != nil && json.Unmarshal([]byte(*saved.ResultJson), &committed) == nil && committed.TurnID == prepared.Turn.ID {
			err = nil
		}
	}
	if err == nil && !prepared.Replay {
		prepared.ctx, prepared.cancel = context.WithCancelCause(ctx)
		s.running[prepared.Turn.ID] = prepared.cancel
	}
	return prepared, true, err
}

func (receipt SyncReceipt) outcome() string {
	var succeeded, remaining int
	for _, source := range receipt.Sources {
		for _, branch := range source.Branches {
			if branch.Status == "success" {
				succeeded++
			} else {
				remaining++
			}
		}
	}
	switch {
	case remaining == 0:
		return "completed"
	case succeeded > 0:
		return "partial"
	default:
		return "failed"
	}
}

func (receipt SyncReceipt) transcriptSummary() string {
	return fmt.Sprintf("Collection sync change #%d, execution turn #%d, ended with status %s. Read pending_changes.get for the per-branch receipt.", receipt.ChangeID, receipt.TurnID, receipt.Status)
}

func (receipt SyncReceipt) allSucceeded() bool { return receipt.outcome() == "completed" }

func (receipt SyncReceipt) withBranch(source, index int, branch collect.SyncBranchReceipt) SyncReceipt {
	receipt.Sources = slices.Clone(receipt.Sources)
	branches := slices.Clone(receipt.Sources[source].Branches)
	branches[index] = branch
	receipt.Sources[source].Branches = branches
	return receipt
}

func updateSyncReceipt(ctx context.Context, tx *db.Queries, receipt SyncReceipt, raw string) error {
	n, err := tx.SaveAgentSyncReceipt(ctx, db.SaveAgentSyncReceiptParams{ChangeID: receipt.ChangeID, Receipt: ptr(raw)})
	if err == nil && n != 1 {
		return ErrPendingConflict
	}
	return err
}

func (prepared PreparedSync) saveSteps(ctx context.Context, tx *db.Queries, receipt SyncReceipt) error {
	steps, err := json.Marshal([]Step{{SyncReceipt: &receipt}})
	if err != nil {
		return err
	}
	return tx.SaveAgentTurnSteps(ctx, db.SaveAgentTurnStepsParams{ID: prepared.Turn.ID, StepsJson: string(steps)})
}

func (s *Service) RunSync(prepared PreparedSync, emit func(StreamEvent) error) {
	defer func() {
		prepared.cancel(nil)
		s.mu.Lock()
		delete(s.running, prepared.Turn.ID)
		s.mu.Unlock()
	}()

	ctx := prepared.ctx
	receipt := prepared.receipt
	disconnected := false
	send := func(event StreamEvent) error {
		err := emit(event)
		disconnected = err != nil
		return err
	}
	err := send(StreamEvent{
		WireEvent:   engine.WireEvent{Type: "start", TurnID: &prepared.Turn.ID, Protocol: &prepared.Turn.Protocol, Model: &prepared.Turn.Model},
		SyncReceipt: &receipt,
	})
	for index, source := range prepared.params.Sources {
		if err != nil {
			break
		}
		sourceReceipt := receipt.Sources[index]
		err = collect.SyncApprovedSource(ctx, s.queries, source, sourceReceipt.Branches, time.UnixMilli(receipt.Until), collect.SyncProgress{
			Starting: func(name string) error {
				label := fmt.Sprintf("Syncing %s · %s", sourceReceipt.Name, name)
				return send(StreamEvent{WireEvent: engine.WireEvent{Type: "working", Label: &label}})
			},
			Save: func(tx *db.Queries, branch int, result collect.SyncBranchReceipt) error {
				current, err := tx.GetAgentTurn(ctx, db.GetAgentTurnParams{ID: prepared.Turn.ID, SessionID: prepared.sessionID})
				if err != nil {
					return err
				}
				if current.Status != "running" {
					return errStopped
				}
				next := receipt.withBranch(index, branch, result)
				raw, err := json.Marshal(next)
				if err != nil {
					return err
				}
				if err := updateSyncReceipt(ctx, tx, next, string(raw)); err != nil {
					return err
				}
				return prepared.saveSteps(ctx, tx, next)
			},
			Completed: func(branch int, result collect.SyncBranchReceipt) error {
				receipt = receipt.withBranch(index, branch, result)
				return send(StreamEvent{
					WireEvent:    engine.WireEvent{Type: "sync-progress"},
					SyncProgress: &SyncBranchProgress{SourceID: source.SourceID, SyncBranchReceipt: result},
				})
			},
		})
	}
	stopped := ctx.Err() != nil || disconnected || errors.Is(err, errStopped)
	if err != nil && !stopped {
		log.Printf("Agent sync turn %d failed: %v", prepared.Turn.ID, err)
	}
	status, final, finishErr := s.finishSync(prepared, stopped, err != nil)
	if finishErr != nil {
		log.Printf("Agent sync turn %d could not save final progress: %v", prepared.Turn.ID, finishErr)
		_ = send(StreamEvent{WireEvent: engine.WireEvent{Type: "error", Message: ptr("Could not save the sync turn.")}})
		return
	}
	_ = send(StreamEvent{WireEvent: engine.WireEvent{Type: "finish", Status: &status}, SyncReceipt: &final})
}

func (s *Service) finishSync(prepared PreparedSync, stopped, interrupted bool) (string, SyncReceipt, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(prepared.ctx), 5*time.Second)
	defer cancel()
	var receipt SyncReceipt
	status := "completed"
	err := s.queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		row, err := tx.GetSessionAgentPendingChange(ctx, db.GetSessionAgentPendingChangeParams{
			ID: prepared.receipt.ChangeID, SessionID: prepared.sessionID,
		})
		if err != nil {
			return err
		}
		if row.ResultJson == nil {
			return errors.New("sync receipt is missing")
		}
		if err := json.Unmarshal([]byte(*row.ResultJson), &receipt); err != nil {
			return err
		}
		if receipt.TurnID != prepared.Turn.ID {
			return ErrPendingConflict
		}
		receipt.Status = receipt.outcome()
		var message *string
		switch {
		case stopped:
			status = "aborted"
			if receipt.Status != "completed" {
				receipt.Status = "stopped"
			}
		case interrupted:
			status = "failed"
			message = ptr("The collection sync was interrupted. Retry the remaining branches from the sync receipt.")
		}
		raw, err := json.Marshal(receipt)
		if err != nil {
			return err
		}
		if err := updateSyncReceipt(ctx, tx, receipt, string(raw)); err != nil {
			return err
		}
		steps, err := json.Marshal([]Step{{SyncReceipt: &receipt}})
		if err != nil {
			return err
		}
		return tx.FinishAgentTurn(ctx, db.FinishAgentTurnParams{
			ID: prepared.Turn.ID, Status: status, StepsJson: string(steps), ErrorMessage: message, FinishedAt: ptr(s.now().UnixMilli()),
		})
	})
	return status, receipt, err
}

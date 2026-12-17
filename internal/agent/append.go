package agent

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/api/events"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/reportannotations"
	"github.com/dev-zapi/weekly-reporter/internal/wiretime"
)

const (
	eventCreateOperation = "events.create"
	maxAppendRecords     = 5
)

var (
	ErrUndoConflict  = errors.New("The appended record has changed or is no longer available.")
	errAppendQuota   = errors.New("This turn has already added five records.")
	errAppendStopped = errors.New("This turn is no longer running.")
)

type WriteReceipt struct {
	ID         int64           `json:"id"`
	TurnID     int64           `json:"turnId"`
	Operation  string          `json:"operation"`
	ResourceID int64           `json:"resourceId"`
	Result     json.RawMessage `json:"result,omitempty"`
	Reason     string          `json:"reason"`
	CreatedAt  int64           `json:"createdAt"`
	Modified   bool            `json:"modified,omitempty"`
	UndoneAt   *int64          `json:"undoneAt,omitempty"`
}

func writeReceiptFromRow(row db.AgentWriteReceipt) WriteReceipt {
	return WriteReceipt{
		ID: row.ID, TurnID: row.TurnID, Operation: row.Operation, ResourceID: row.ResourceID,
		Result: json.RawMessage(row.ResultJson), Reason: row.Reason, CreatedAt: agentWireTimestamp(row.CreatedAt),
		Modified: row.Modified, UndoneAt: agentWireOptionalTimestamp(row.UndoneAt),
	}
}

func loadTurn(ctx context.Context, queries *db.Queries, row db.AgentTurn) (Turn, error) {
	turn, err := turnFromRow(row)
	if err != nil {
		return turn, err
	}
	var writes []*ToolRecord
	changes := map[int64]*PendingChangeRef{}
	for i := range turn.Steps {
		for j := range turn.Steps[i].Tools {
			record := &turn.Steps[i].Tools[j]
			if record.WriteReceiptID != 0 {
				writes = append(writes, record)
			}
			if record.PendingChange != nil {
				id := record.PendingChange.ID
				if changes[id] == nil {
					saved, err := queries.GetSessionAgentPendingChange(ctx, db.GetSessionAgentPendingChangeParams{ID: id, SessionID: row.SessionID})
					if err != nil {
						return Turn{}, err
					}
					reference := pendingChangeRef(saved)
					changes[id] = &reference
				}
				record.PendingChange = changes[id]
			}
		}
	}
	if len(writes) == 0 {
		return turn, nil
	}
	rows, err := queries.ListAgentWriteReceipts(ctx, row.ID)
	if err != nil {
		return Turn{}, err
	}
	turn.WriteReceipts = make([]WriteReceipt, 0, len(rows))
	for _, row := range rows {
		turn.WriteReceipts = append(turn.WriteReceipts, writeReceiptFromRow(row))
	}
	for _, record := range writes {
		for i := range turn.WriteReceipts {
			if turn.WriteReceipts[i].ID == record.WriteReceiptID {
				record.writeReceipt = &turn.WriteReceipts[i]
				break
			}
		}
		if record.writeReceipt == nil {
			saved, err := queries.GetSessionAgentWriteReceipt(ctx, db.GetSessionAgentWriteReceiptParams{
				SessionID: row.SessionID, ID: record.WriteReceiptID,
			})
			if err != nil {
				return Turn{}, err
			}
			receipt := writeReceiptFromRow(saved)
			record.writeReceipt = &receipt
		}
	}
	return turn, nil
}

type manualEventParams struct {
	Content   string  `json:"content"`
	EventTime *string `json:"eventTime"`
}

func (s *Service) appendManualEvent(
	ctx context.Context, prepared PreparedTurn, turn *Turn, record *ToolRecord,
	raw json.RawMessage, reason string, evidence *ChangeEvidence, save func(*db.Queries) error,
) error {
	var params *manualEventParams
	reason = strings.TrimSpace(reason)
	if err := decodeObject(string(raw), &params); err != nil || params == nil || reason == "" {
		record.Error = "events.create requires a reason and a params object containing content and optional eventTime"
		return nil
	}
	if err := events.ValidateManualContent(params.Content); err != nil {
		record.Error = err.Error()
		return nil
	}
	now := s.now()
	eventTime := now
	var eventSeconds *int64
	if params.EventTime != nil {
		parsed, ok := wiretime.ParseOffsetInstant(*params.EventTime)
		if !ok {
			record.Error = "eventTime " + wiretime.DateFilterFormatMessage
			return nil
		}
		eventTime = parsed.Instant
		eventSeconds = ptr(eventTime.Unix())
	}

	// Same content and effective explicit time in a turn are a retry, even
	// when a model sends the retry with a different provider call ID.
	canonical, _ := json.Marshal(struct {
		Content string
		Time    *int64
	}{params.Content, eventSeconds})
	key := appendKey(turn.ID, eventCreateOperation, canonical)
	userMessage := strings.Join(strings.Fields(turn.Message), " ")
	contentFromUser := strings.Contains(userMessage, strings.Join(strings.Fields(params.Content), " "))
	timeFromUser := params.EventTime == nil || strings.Contains(userMessage, *params.EventTime)
	if appendRequiresReview(eventCreateOperation, appendRequested(turn.Message, eventCreateOperation), evidence, contentFromUser && timeFromUser) {
		if found, err := s.reuseAppend(ctx, record, key, save); found || err != nil {
			return err
		}
		// Bind the effective time to this request while review is pending.
		if eventSeconds == nil {
			eventTime = prepared.requestTime
		}
		return s.proposeChange(ctx, prepared.sessionID, turn, record, eventCreateOperation,
			eventCreateParams{Content: params.Content, EventTime: eventTime.Unix()}, reason, evidence, save)
	}

	return s.executeAppend(ctx, prepared.sessionID, record, key, reason, now, save, func(tx *db.Queries) (int64, any, error) {
		event, err := events.CreateManualEvent(ctx, tx, params.Content, eventTime, now)
		return event.ID, event, err
	})
}

func appendKey(turnID int64, operation string, canonical []byte) db.FindAgentWriteReceiptParams {
	fingerprint := sha256.Sum256(canonical)
	return db.FindAgentWriteReceiptParams{
		TurnID: turnID, Operation: operation, RequestKey: hex.EncodeToString(fingerprint[:]),
	}
}

func (record *ToolRecord) useWriteReceipt(row db.AgentWriteReceipt) {
	receipt := writeReceiptFromRow(row)
	record.WriteReceiptID = receipt.ID
	record.writeReceipt = &receipt
}

// An append can be retried after subsequent reads have introduced untrusted evidence.
func (s *Service) reuseAppend(ctx context.Context, record *ToolRecord, key db.FindAgentWriteReceiptParams, save func(*db.Queries) error) (bool, error) {
	existing, err := s.queries.FindAgentWriteReceipt(ctx, key)
	switch {
	case err == nil:
		record.useWriteReceipt(existing)
		return true, save(s.queries)
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	default:
		return false, err
	}
}

func (s *Service) executeAppend(
	ctx context.Context, sessionID int64, record *ToolRecord, key db.FindAgentWriteReceiptParams,
	reason string, now time.Time, save func(*db.Queries) error, apply func(*db.Queries) (int64, any, error),
) error {
	err := s.queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		row, err := tx.FindAgentWriteReceipt(ctx, key)
		if err == nil {
			record.useWriteReceipt(row)
			return save(tx)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		source, err := tx.GetAgentTurn(ctx, db.GetAgentTurnParams{SessionID: sessionID, ID: key.TurnID})
		if err != nil {
			return err
		}
		if source.Status != "running" {
			return errAppendStopped
		}
		added, err := tx.CountAgentWriteReceipts(ctx, key.TurnID)
		if err != nil {
			return err
		}
		if added >= maxAppendRecords {
			return errAppendQuota
		}
		id, value, err := apply(tx)
		if err != nil {
			return err
		}
		result, err := json.Marshal(value)
		if err != nil {
			return err
		}
		row, err = tx.CreateAgentWriteReceipt(ctx, db.CreateAgentWriteReceiptParams{
			TurnID: key.TurnID, Operation: key.Operation, RequestKey: key.RequestKey,
			ResourceID: id, ResultJson: string(result), Reason: reason, CreatedAt: now.Unix(),
		})
		if err != nil {
			return err
		}
		record.useWriteReceipt(row)
		return save(tx)
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errAppendQuota):
		record.ErrorCode = "AGENT_APPEND_LIMIT"
		record.Error = err.Error()
		return nil
	case errors.Is(err, errAppendStopped):
		return err
	case errors.Is(err, sql.ErrNoRows):
		record.Error = "The target no longer exists."
		return nil
	case isPlanInputError(err), errors.Is(err, reportannotations.ErrMissingAnnotation), errors.Is(err, reportannotations.ErrMissingFinal):
		record.Error = err.Error()
		return nil
	}

	// The request can end during COMMIT. Check the receipt independently of
	// that request before reporting the outcome or allowing another write.
	record.WriteReceiptID, record.writeReceipt = 0, nil
	verifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	row, rowsErr := s.queries.FindAgentWriteReceipt(verifyCtx, key)
	switch {
	case rowsErr == nil:
		record.useWriteReceipt(row)
		return nil
	case errors.Is(rowsErr, sql.ErrNoRows):
		log.Printf("Agent turn %d could not append via %s: %v", key.TurnID, key.Operation, err)
		record.Error = "Could not save " + key.Operation + "."
		return nil
	default:
		return fmt.Errorf("could not verify Agent turn %d append receipt: %w", key.TurnID, rowsErr)
	}
}

func (turn Turn) latestUntrustedRead() *ChangeEvidence {
	for i := len(turn.Steps) - 1; i >= 0; i-- {
		tools := turn.Steps[i].Tools
		for j := len(tools) - 1; j >= 0; j-- {
			if evidence := tools[j].untrustedRead(turn.ID); evidence != nil {
				return evidence
			}
		}
	}
	return nil
}

func (tool ToolRecord) untrustedRead(turnID int64) *ChangeEvidence {
	if tool.Receipt != nil && (len(tool.Receipt.Events) > 0 || tool.Receipt.Untrusted) {
		return &ChangeEvidence{TurnID: turnID, ToolCallID: tool.ID, Operation: tool.Receipt.Operation}
	}
	return nil
}

func (s *Service) UndoWriteReceipt(ctx context.Context, sessionID, receiptID int64) (WriteReceipt, error) {
	var receipt WriteReceipt
	err := s.queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		row, err := tx.GetSessionAgentWriteReceipt(ctx, db.GetSessionAgentWriteReceiptParams{ID: receiptID, SessionID: sessionID})
		if err != nil {
			return err
		}
		if row.UndoneAt != nil {
			receipt = writeReceiptFromRow(row)
			return nil
		}
		if row.Modified {
			return ErrUndoConflict
		}
		turn, err := tx.GetAgentTurn(ctx, db.GetAgentTurnParams{SessionID: sessionID, ID: row.TurnID})
		if err != nil {
			return err
		}
		if turn.Status == "running" {
			return ErrConflict
		}
		switch row.Operation {
		case eventCreateOperation:
			err = events.DeleteManualEvent(ctx, tx, row.ResourceID, true)
		case planCreateOperation, planCommentAddOperation:
			err = undoPlanAppend(ctx, tx, row, s.now().Unix())
		case annotationReplyOperation:
			err = undoAnnotationReply(ctx, tx, row, s.now().Unix())
		case reportCreateOperation:
			err = undoReportAppend(ctx, tx, row)
		default:
			return ErrUndoConflict
		}
		switch {
		case errors.Is(err, sql.ErrNoRows), errors.Is(err, events.ErrNotManual):
			return ErrUndoConflict
		case err != nil:
			return err
		}
		row, err = tx.MarkAgentWriteReceiptUndone(ctx, db.MarkAgentWriteReceiptUndoneParams{
			ID: receiptID, UndoneAt: ptr(s.now().Unix()),
		})
		if err != nil {
			return err
		}
		receipt = writeReceiptFromRow(row)
		return nil
	})
	return receipt, err
}

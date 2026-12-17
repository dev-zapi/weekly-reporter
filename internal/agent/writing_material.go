package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/reports"
)

const readWritingInputsOperation = "reports.read_writing_inputs"

type WritingMaterialReceipt struct {
	ReceiptID int64 `json:"receiptId"`
	TurnID    int64 `json:"turnId"`
	CreatedAt int64 `json:"createdAt"`
	reports.WritingInputs
}

func writingMaterialFromRow(row db.AgentWritingMaterial) (WritingMaterialReceipt, error) {
	material := WritingMaterialReceipt{ReceiptID: row.ID, TurnID: row.TurnID, CreatedAt: agentWireTimestamp(row.CreatedAt)}
	err := json.Unmarshal([]byte(row.MaterialJson), &material.WritingInputs)
	return material, err
}

func (s *Service) WritingMaterial(ctx context.Context, sessionID, receiptID int64) (WritingMaterialReceipt, error) {
	return loadWritingMaterial(ctx, s.queries, sessionID, receiptID)
}

func loadWritingMaterial(ctx context.Context, q *db.Queries, sessionID, receiptID int64) (WritingMaterialReceipt, error) {
	row, err := q.GetSessionAgentWritingMaterial(ctx, db.GetSessionAgentWritingMaterialParams{
		ID: receiptID, SessionID: sessionID,
	})
	if err != nil {
		return WritingMaterialReceipt{}, err
	}
	return writingMaterialFromRow(row)
}

func (s *Service) readWritingMaterial(
	ctx context.Context, prepared PreparedTurn, turn *Turn, record *ToolRecord, raw json.RawMessage,
	save func(*db.Queries) error,
) error {
	var params struct {
		reportAudienceParams
		TemplateID string `json:"templateId"`
		StyleKey   string `json:"styleKey"`
	}
	if err := decodeObject(string(raw), &params); err != nil || params.ID < 1 || !reports.ValidAudience(params.Audience) {
		record.Error = readWritingInputsOperation + " requires a positive id and an explicit leadership or personal audience"
		return nil
	}
	err := s.queries.InImmediateTx(ctx, func(tx *db.Queries) error {
		current, err := tx.GetAgentTurn(ctx, db.GetAgentTurnParams{ID: turn.ID, SessionID: prepared.sessionID})
		if err != nil {
			return err
		}
		if current.Status != "running" {
			return errAppendStopped
		}
		row, err := tx.FindAgentWritingMaterial(ctx, db.FindAgentWritingMaterialParams{TurnID: turn.ID, ToolCallID: record.ID})
		if errors.Is(err, sql.ErrNoRows) {
			inputs, err := reports.ReadWritingInputs(ctx, tx, params.ID, params.Audience, params.TemplateID, params.StyleKey)
			if err != nil {
				return err
			}
			material, err := json.Marshal(inputs)
			if err != nil {
				return err
			}
			row, err = tx.CreateAgentWritingMaterial(ctx, db.CreateAgentWritingMaterialParams{
				TurnID: turn.ID, ToolCallID: record.ID, ReportID: inputs.ReportID, Audience: inputs.Audience,
				SourceRevision: inputs.SourceRevision, MaterialJson: string(material), CreatedAt: s.now().Unix(),
			})
			if err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		receipt, err := writingMaterialFromRow(row)
		if err != nil {
			return err
		}
		result, err := json.Marshal(receipt)
		if err != nil {
			return err
		}
		record.Receipt = &ReadReceipt{
			Operation: readWritingInputsOperation, Source: "Report writing materials",
			Result: result, Untrusted: true,
		}
		return save(tx)
	})
	if err == nil {
		return nil
	}
	record.Receipt = nil
	switch {
	case errors.Is(err, reports.ErrReportNotFound):
		record.ErrorCode = "REPORT_NOT_FOUND"
	case errors.Is(err, reports.ErrTemplateNotFound):
		record.ErrorCode = "TEMPLATE_NOT_FOUND"
	case errors.Is(err, reports.ErrStyleNotFound):
		record.ErrorCode = "STYLE_NOT_FOUND"
	default:
		return err
	}
	record.Error = err.Error()
	return nil
}

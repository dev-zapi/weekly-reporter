-- name: CreateAgentWriteReceipt :one
INSERT INTO agent_write_receipts (turn_id, operation, request_key, resource_id, result_json, reason, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: FindAgentWriteReceipt :one
SELECT * FROM agent_write_receipts WHERE turn_id = ? AND operation = ? AND request_key = ?;

-- name: CountAgentWriteReceipts :one
SELECT count(*) FROM agent_write_receipts WHERE turn_id = ?;

-- name: ListAgentWriteReceipts :many
SELECT * FROM agent_write_receipts WHERE turn_id = ? ORDER BY id;

-- name: GetSessionAgentWriteReceipt :one
SELECT * FROM agent_write_receipts
WHERE agent_write_receipts.id = sqlc.arg(id)
  AND turn_id IN (SELECT id FROM agent_turns WHERE session_id = sqlc.arg(session_id));

-- name: MarkAgentWriteReceiptUndone :one
UPDATE agent_write_receipts SET undone_at = ? WHERE id = ? RETURNING *;

-- name: SaveAgentSyncReceipt :execrows
UPDATE agent_pending_changes
SET result_json = sqlc.arg(receipt)
WHERE id = sqlc.arg(change_id) AND status = 'confirmed';

-- name: RecoverAgentSyncReceipts :exec
UPDATE agent_pending_changes
SET result_json = json_set(result_json, '$.status', 'stopped')
WHERE operation = 'collect_sources.sync' AND status = 'confirmed'
  AND json_extract(result_json, '$.status') = 'running'
  AND json_extract(result_json, '$.turnId') IN (SELECT id FROM agent_turns WHERE status = 'running');

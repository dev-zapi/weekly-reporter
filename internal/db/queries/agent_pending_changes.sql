-- name: CreateAgentPendingChange :one
INSERT INTO agent_pending_changes (
    turn_id, operation, params_json, reason, source_json, target, version, before_json, diff_json, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: FindAgentPendingChange :one
SELECT * FROM agent_pending_changes
WHERE turn_id = ? AND operation = ? AND params_json = ? AND version = ?;

-- name: GetSessionAgentPendingChange :one
SELECT * FROM agent_pending_changes
WHERE agent_pending_changes.id = sqlc.arg(id)
  AND turn_id IN (SELECT id FROM agent_turns WHERE session_id = sqlc.arg(session_id));

-- name: CountSessionAgentPendingChanges :one
SELECT COUNT(*) FROM agent_pending_changes
WHERE status = 'pending' AND turn_id IN (SELECT id FROM agent_turns WHERE session_id = ?);

-- name: ListSessionAgentPendingChanges :many
SELECT * FROM agent_pending_changes
WHERE turn_id IN (SELECT id FROM agent_turns WHERE session_id = sqlc.arg(session_id))
  AND (sqlc.arg(before_id) = 0 OR id < sqlc.arg(before_id))
  AND (sqlc.arg(status_filter) = '' OR status = sqlc.arg(status_filter)
       OR (sqlc.arg(status_filter) = 'resolved' AND status IN ('confirmed', 'discarded')))
ORDER BY id DESC
LIMIT sqlc.arg(page_size);

-- name: ResolveAgentPendingChange :one
UPDATE agent_pending_changes
SET status = ?, result_json = ?, resolved_at = ?
WHERE id = ? AND status = 'pending'
RETURNING *;

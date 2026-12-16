-- name: CreateAgentSession :one
INSERT INTO agent_sessions (title, instructions, created_at, updated_at)
VALUES (sqlc.arg(title), sqlc.arg(instructions), sqlc.arg(created_at), sqlc.arg(created_at))
RETURNING *;

-- name: GetAgentSession :one
SELECT * FROM agent_sessions WHERE id = ?;

-- name: ListAgentSessions :many
SELECT * FROM agent_sessions
WHERE archived = sqlc.arg(archived)
  AND (sqlc.arg(before_id) = 0 OR id < sqlc.arg(before_id))
ORDER BY id DESC
LIMIT sqlc.arg(page_size);

-- name: AdvanceAgentSession :one
UPDATE agent_sessions
SET version = version + 1, updated_at = sqlc.arg(updated_at),
    title = CASE WHEN version = 0 THEN sqlc.arg(title) ELSE title END
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: UpdateAgentSession :one
UPDATE agent_sessions
SET title = sqlc.arg(title), archived = sqlc.arg(archived),
    version = version + 1, updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteAgentSession :exec
DELETE FROM agent_sessions WHERE id = ?;

-- name: CreateAgentTurn :one
INSERT INTO agent_turns (
    session_id, sequence, client_submission_id, message, time_zone, status, protocol, model, created_at, expected_session_version, model_parameters_json, page_context_json, skill_context_json
) VALUES (
    sqlc.arg(session_id),
    (SELECT coalesce(max(sequence), 0) + 1 FROM agent_turns WHERE session_id = sqlc.arg(session_id)),
    sqlc.arg(client_submission_id), sqlc.arg(message), sqlc.arg(time_zone), 'running',
    sqlc.arg(protocol), sqlc.arg(model), sqlc.arg(created_at), sqlc.arg(expected_session_version), sqlc.narg(model_parameters_json), sqlc.narg(page_context_json), sqlc.narg(skill_context_json)
)
RETURNING *;

-- name: GetAgentTurn :one
SELECT * FROM agent_turns WHERE session_id = ? AND id = ?;

-- name: GetAgentTurnBySubmission :one
SELECT * FROM agent_turns WHERE session_id = ? AND client_submission_id = ?;

-- name: HasActiveAgentTurn :one
SELECT CAST(EXISTS(SELECT 1 FROM agent_turns WHERE session_id = ? AND status = 'running') AS INTEGER);

-- name: ListAgentTurns :many
SELECT * FROM agent_turns
WHERE session_id = sqlc.arg(session_id)
  AND (sqlc.arg(before_sequence) = 0 OR sequence < sqlc.arg(before_sequence))
ORDER BY sequence DESC
LIMIT sqlc.arg(page_size);

-- name: SaveAgentTurnSteps :exec
UPDATE agent_turns
SET steps_json = sqlc.arg(steps_json),
    skill_context_json = coalesce(sqlc.narg(skill_context_json), skill_context_json)
WHERE id = sqlc.arg(id) AND status = 'running';

-- name: FinishAgentTurn :exec
UPDATE agent_turns
SET steps_json = ?, status = ?, error_message = ?, finished_at = ?
WHERE id = ? AND status = 'running';

-- name: RecoverAgentTurns :exec
UPDATE agent_turns
SET status = 'aborted', error_message = 'The server restarted before this turn finished.', finished_at = ?,
    steps_json = CASE WHEN json_valid(steps_json) AND json_extract(steps_json, '$[0].syncReceipt.status') = 'running'
                      THEN json_set(steps_json, '$[0].syncReceipt.status', 'stopped') ELSE steps_json END
WHERE status = 'running';

-- name: ListAgentSkillWorkflowTurns :many
SELECT * FROM agent_turns
WHERE session_id = sqlc.arg(session_id) AND id < sqlc.arg(current_id)
  AND (id = sqlc.arg(workflow_id) OR json_extract(skill_context_json, '$.use.workflowTurnId') = sqlc.arg(workflow_id))
ORDER BY sequence DESC;

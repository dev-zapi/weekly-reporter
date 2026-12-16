-- name: CreateAgentWritingMaterial :one
INSERT INTO agent_writing_materials (turn_id, tool_call_id, report_id, audience, source_revision, material_json, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetSessionAgentWritingMaterial :one
SELECT agent_writing_materials.*
FROM agent_writing_materials
JOIN agent_turns ON agent_turns.id = agent_writing_materials.turn_id
WHERE agent_writing_materials.id = sqlc.arg(id) AND agent_turns.session_id = sqlc.arg(session_id);

-- name: FindAgentWritingMaterial :one
SELECT * FROM agent_writing_materials WHERE turn_id = ? AND tool_call_id = ?;

-- name: CountAgentWritingMaterialsForReport :one
SELECT count(*) FROM agent_writing_materials WHERE report_id = ?;

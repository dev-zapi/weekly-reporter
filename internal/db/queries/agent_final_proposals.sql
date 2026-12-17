-- name: CreateAgentFinalProposal :one
INSERT INTO agent_final_proposals (
    session_id, turn_id, writing_material_id, report_id, variant_id, audience, source_revision, content, summary_json, created_at, annotation_handling_json
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(turn_id) DO NOTHING
RETURNING *;

-- name: GetAgentFinalProposal :one
SELECT * FROM agent_final_proposals WHERE session_id = ? AND id = ?;

-- name: ListAgentWritingHistory :many
SELECT * FROM agent_final_proposals
WHERE session_id = ? AND report_id = ? AND audience = ? AND variant_id = ? AND source_revision = ?
ORDER BY id DESC LIMIT 8;

-- name: AcceptAgentFinalProposal :one
UPDATE agent_final_proposals
SET status = 'accepted', reviewed_at = ?, adopted_baseline_content = ?, adoption_receipt_json = ?
WHERE id = ? AND status = 'pending'
RETURNING *;

-- name: RejectAgentFinalProposal :one
UPDATE agent_final_proposals SET status = 'rejected', reviewed_at = ?
WHERE id = ? AND status = 'pending'
RETURNING *;

-- name: HasAdoptedAgentProposalForSession :one
SELECT EXISTS (SELECT 1 FROM agent_final_proposals WHERE session_id = ? AND status = 'accepted');

-- name: HasAdoptedAgentProposalForReport :one
SELECT EXISTS (SELECT 1 FROM agent_final_proposals WHERE report_id = ? AND status = 'accepted');

-- name: GetAdoptedAgentFinalProposal :one
SELECT * FROM agent_final_proposals WHERE id = ? AND variant_id = ? AND report_id = ? AND audience = ? AND status = 'accepted';

-- name: ListAdoptedAgentFinalProposals :many
SELECT id, session_id, source_revision, reviewed_at
FROM agent_final_proposals
WHERE report_id = ? AND audience = ? AND status = 'accepted'
ORDER BY id DESC;

-- name: RecordAgentFinalDirectEdit :exec
INSERT INTO agent_final_direct_edits (proposal_id, final_revision, content, created_at)
VALUES (?, ?, ?, ?);

-- name: ListAgentFinalDirectEdits :many
SELECT final_revision, created_at FROM agent_final_direct_edits WHERE proposal_id = ? ORDER BY final_revision;

-- name: ListAdoptedLegacyFinalProposals :many
SELECT p.id, p.session_id, p.source_revision, p.accepted_at
FROM generation_proposals p JOIN generation_sessions s ON p.session_id = s.id
WHERE s.report_id = ? AND s.variant = ? AND p.status = 'accepted'
ORDER BY p.id DESC;

-- name: GetAdoptedLegacyFinalProposal :one
SELECT p.id, p.session_id, p.content, CAST(p.summary AS BLOB) AS summary, p.source_revision, p.baseline_content,
       p.accepted_at, s.template_id, s.template_name, s.template_content, s.ai_style_key
FROM generation_proposals p JOIN generation_sessions s ON p.session_id = s.id
WHERE s.report_id = ? AND s.variant = ? AND p.id = ? AND p.status = 'accepted';

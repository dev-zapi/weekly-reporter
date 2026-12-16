-- name: LegacyReportGenerationEnabled :one
SELECT EXISTS (SELECT 1 FROM agent_cutover WHERE id = 1 AND legacy_generation);

-- name: HasEverAdoptedAgentProposal :one
SELECT EXISTS (SELECT 1 FROM agent_final_proposals WHERE status = 'accepted');

-- name: SetLegacyReportGeneration :exec
INSERT INTO agent_cutover (id, legacy_generation) VALUES (1, ?)
ON CONFLICT(id) DO UPDATE SET legacy_generation = excluded.legacy_generation;

-- name: CountAgentSharedWriteReceipts :one
SELECT COUNT(*) FROM agent_write_receipts WHERE undone_at IS NULL;

-- name: CountAgentConfirmedChanges :one
SELECT COUNT(*) FROM agent_pending_changes WHERE status = 'confirmed';

-- name: AdvanceFinalReviewsAfterAgentRollback :execrows
UPDATE report_variants SET final_revision = final_revision + 1;

-- name: AdvanceLegacyFinalReviewsAfterAgentRollback :execrows
UPDATE reports SET legacy_final_revision = legacy_final_revision + 1
WHERE NOT EXISTS (SELECT 1 FROM report_variants WHERE report_id = reports.id AND variant = 'personal');

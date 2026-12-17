-- Early Agent builds wrote contemporary lifecycle timestamps in milliseconds.
-- Values below 100000000000 are already seconds (the cutoff is year 5138 in seconds).
UPDATE agent_sessions SET created_at = created_at / 1000 WHERE created_at >= 100000000000;
--> statement-breakpoint
UPDATE agent_sessions SET updated_at = updated_at / 1000 WHERE updated_at >= 100000000000;
--> statement-breakpoint
UPDATE agent_turns SET created_at = created_at / 1000 WHERE created_at >= 100000000000;
--> statement-breakpoint
UPDATE agent_turns SET finished_at = finished_at / 1000 WHERE finished_at >= 100000000000;
--> statement-breakpoint
UPDATE agent_write_receipts SET created_at = created_at / 1000 WHERE created_at >= 100000000000;
--> statement-breakpoint
UPDATE agent_write_receipts SET undone_at = undone_at / 1000 WHERE undone_at >= 100000000000;
--> statement-breakpoint
UPDATE agent_pending_changes SET created_at = created_at / 1000 WHERE created_at >= 100000000000;
--> statement-breakpoint
UPDATE agent_pending_changes SET resolved_at = resolved_at / 1000 WHERE resolved_at >= 100000000000;
--> statement-breakpoint
UPDATE agent_writing_materials SET created_at = created_at / 1000 WHERE created_at >= 100000000000;
--> statement-breakpoint
UPDATE agent_final_proposals SET created_at = created_at / 1000 WHERE created_at >= 100000000000;
--> statement-breakpoint
UPDATE agent_final_proposals SET reviewed_at = reviewed_at / 1000 WHERE reviewed_at >= 100000000000;

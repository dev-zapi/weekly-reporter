ALTER TABLE agent_sessions ADD COLUMN archived BOOLEAN NOT NULL DEFAULT FALSE;
--> statement-breakpoint
ALTER TABLE agent_turns ADD COLUMN expected_session_version INTEGER NOT NULL DEFAULT 0;
--> statement-breakpoint
UPDATE agent_turns SET expected_session_version = sequence - 1;

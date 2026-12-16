CREATE TABLE agent_sessions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    title TEXT NOT NULL,
    instructions TEXT NOT NULL,
    version INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
--> statement-breakpoint
CREATE TABLE agent_turns (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id INTEGER NOT NULL REFERENCES agent_sessions(id) ON DELETE CASCADE,
    sequence INTEGER NOT NULL,
    client_submission_id TEXT NOT NULL,
    message TEXT NOT NULL,
    time_zone TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('running', 'completed', 'aborted', 'failed')),
    protocol TEXT NOT NULL,
    model TEXT NOT NULL,
    steps_json TEXT NOT NULL DEFAULT '[]',
    error_message TEXT,
    created_at INTEGER NOT NULL,
    finished_at INTEGER,
    UNIQUE (session_id, sequence),
    UNIQUE (session_id, client_submission_id)
);
--> statement-breakpoint
CREATE UNIQUE INDEX agent_turns_active_session ON agent_turns(session_id) WHERE status = 'running';

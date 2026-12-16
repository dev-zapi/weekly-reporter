CREATE TABLE agent_pending_changes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    turn_id INTEGER NOT NULL REFERENCES agent_turns(id) ON DELETE CASCADE,
    operation TEXT NOT NULL,
    params_json TEXT NOT NULL,
    reason TEXT NOT NULL,
    source_json TEXT NOT NULL,
    target TEXT NOT NULL,
    version TEXT NOT NULL,
    before_json TEXT NOT NULL,
    diff_json TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'confirmed', 'discarded')),
    result_json TEXT,
    created_at INTEGER NOT NULL,
    resolved_at INTEGER,
    UNIQUE (turn_id, operation, params_json, version)
);

CREATE TABLE agent_writing_materials (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    turn_id INTEGER NOT NULL REFERENCES agent_turns(id) ON DELETE CASCADE,
    tool_call_id TEXT NOT NULL,
    report_id INTEGER NOT NULL,
    audience TEXT NOT NULL CHECK (audience IN ('leadership', 'personal')),
    source_revision INTEGER NOT NULL,
    material_json TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE (turn_id, tool_call_id)
);
--> statement-breakpoint
CREATE INDEX agent_writing_materials_report ON agent_writing_materials(report_id);

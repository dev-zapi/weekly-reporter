CREATE TABLE agent_final_proposals (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id INTEGER NOT NULL REFERENCES agent_sessions(id) ON DELETE CASCADE,
    turn_id INTEGER NOT NULL UNIQUE REFERENCES agent_turns(id) ON DELETE CASCADE,
    writing_material_id INTEGER NOT NULL REFERENCES agent_writing_materials(id) ON DELETE CASCADE,
    report_id INTEGER NOT NULL,
    variant_id INTEGER NOT NULL,
    audience TEXT NOT NULL CHECK (audience IN ('leadership', 'personal')),
    source_revision INTEGER NOT NULL,
    content TEXT NOT NULL,
    summary_json TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'accepted', 'rejected')),
    created_at INTEGER NOT NULL,
    reviewed_at INTEGER,
    adopted_baseline_content TEXT,
    adoption_receipt_json TEXT
);
--> statement-breakpoint
CREATE INDEX agent_final_proposals_report ON agent_final_proposals(report_id, audience, status);
--> statement-breakpoint
CREATE INDEX agent_final_proposals_session ON agent_final_proposals(session_id, report_id, audience, source_revision);
--> statement-breakpoint
ALTER TABLE report_variants ADD COLUMN agent_proposal_id INTEGER REFERENCES agent_final_proposals(id);
--> statement-breakpoint
CREATE TABLE agent_final_direct_edits (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    proposal_id INTEGER NOT NULL REFERENCES agent_final_proposals(id),
    final_revision INTEGER NOT NULL,
    content TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE (proposal_id, final_revision)
);

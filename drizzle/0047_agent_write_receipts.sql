CREATE TABLE agent_write_receipts (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    turn_id INTEGER NOT NULL REFERENCES agent_turns(id) ON DELETE CASCADE,
    operation TEXT NOT NULL,
    request_key TEXT NOT NULL,
    resource_id INTEGER NOT NULL,
    result_json TEXT NOT NULL,
    reason TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    modified BOOLEAN NOT NULL DEFAULT FALSE,
    undone_at INTEGER,
    UNIQUE (turn_id, operation, request_key)
);
--> statement-breakpoint
CREATE INDEX agent_write_receipts_resource ON agent_write_receipts(operation, resource_id);
--> statement-breakpoint
CREATE INDEX report_event_snapshots_raw_event ON report_event_snapshots(raw_event_id);
--> statement-breakpoint
CREATE TRIGGER agent_event_write_receipt_modified
AFTER UPDATE ON raw_events
WHEN OLD.content IS NOT NEW.content
  OR OLD.event_time IS NOT NEW.event_time
  OR OLD.is_important IS NOT NEW.is_important
  OR OLD.source IS NOT NEW.source
  OR OLD.metadata IS NOT NEW.metadata
  OR OLD.category IS NOT NEW.category
  OR OLD.updated_at IS NOT NEW.updated_at
  OR OLD.created_at IS NOT NEW.created_at
BEGIN
    UPDATE agent_write_receipts
    SET modified = TRUE
    WHERE operation = 'events.create' AND resource_id = OLD.id AND NOT modified;
END;

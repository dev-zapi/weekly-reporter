CREATE TABLE report_annotation_entries (
  id integer PRIMARY KEY AUTOINCREMENT NOT NULL,
  annotation_id integer NOT NULL REFERENCES report_annotations(id) ON DELETE CASCADE,
  kind text NOT NULL CHECK (kind IN ('reply', 'resolved', 'reopened', 'reanchored')),
  body text,
  author text NOT NULL,
  created_at integer NOT NULL,
  CHECK ((kind = 'reply' AND body IS NOT NULL) OR (kind <> 'reply' AND body IS NULL))
);
--> statement-breakpoint
CREATE INDEX report_annotation_entries_thread_idx ON report_annotation_entries (annotation_id, id);
--> statement-breakpoint
CREATE TABLE report_annotation_references (
  annotation_id integer NOT NULL REFERENCES report_annotations(id) ON DELETE CASCADE,
  referenced_event_id integer NOT NULL,
  PRIMARY KEY (annotation_id, referenced_event_id)
);
--> statement-breakpoint
CREATE INDEX report_annotation_references_event_idx ON report_annotation_references (referenced_event_id);
--> statement-breakpoint
CREATE TABLE report_annotation_reply_references (
  reply_id integer NOT NULL REFERENCES report_annotation_entries(id) ON DELETE CASCADE,
  referenced_event_id integer NOT NULL,
  PRIMARY KEY (reply_id, referenced_event_id)
);
--> statement-breakpoint
CREATE INDEX report_annotation_reply_references_event_idx ON report_annotation_reply_references (referenced_event_id);
--> statement-breakpoint
-- Index bodies created while the annotation creation API preceded threads.
-- Use the same ECMAScript whitespace and decimal token boundaries as ParseReferences.
WITH RECURSIVE
whitespace(code) AS (
  VALUES (9), (10), (11), (12), (13), (0x00a0), (0x1680),
         (0x2000), (0x2001), (0x2002), (0x2003), (0x2004), (0x2005),
         (0x2006), (0x2007), (0x2008), (0x2009), (0x200a),
         (0x2028), (0x2029), (0x202f), (0x205f), (0x3000), (0xfeff)
),
ordered_whitespace(step, code) AS (
  SELECT row_number() OVER (ORDER BY code), code FROM whitespace
),
normalized(annotation_id, step, body) AS (
  SELECT id, 0, body FROM report_annotations WHERE instr(body, '@') > 0
  UNION ALL
  SELECT annotation_id, normalized.step + 1, replace(body, char(code), ' ')
  FROM normalized JOIN ordered_whitespace ON ordered_whitespace.step = normalized.step + 1
),
tokens(annotation_id, token, tail) AS (
  SELECT annotation_id, X'', CAST(body || ' ' AS BLOB)
  FROM normalized WHERE step = (SELECT count(*) FROM whitespace)
  UNION ALL
  SELECT annotation_id, substr(tail, 1, instr(tail, X'20') - 1), substr(tail, instr(tail, X'20') + 1)
  FROM tokens WHERE instr(tail, X'20') > 0
),
citations(annotation_id, digits) AS (
  SELECT annotation_id, CAST(substr(token, 2) AS TEXT)
  FROM tokens WHERE substr(token, 1, 1) = X'40' AND instr(token, X'00') = 0
)
INSERT OR IGNORE INTO report_annotation_references (annotation_id, referenced_event_id)
SELECT annotation_id, CAST(digits AS INTEGER) FROM citations
WHERE digits <> '' AND digits NOT GLOB '*[^0-9]*' AND CAST(digits AS INTEGER) > 0;

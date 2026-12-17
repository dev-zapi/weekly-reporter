CREATE TABLE report_annotation_counters (
  variant_id integer PRIMARY KEY NOT NULL,
  report_id integer NOT NULL,
  last_number integer NOT NULL CHECK (last_number > 0),
  FOREIGN KEY (report_id) REFERENCES reports(id)
);
--> statement-breakpoint
CREATE INDEX report_annotation_counters_report_idx ON report_annotation_counters (report_id);
--> statement-breakpoint
CREATE TABLE report_annotations (
  id integer PRIMARY KEY AUTOINCREMENT NOT NULL,
  variant_id integer NOT NULL,
  number integer NOT NULL CHECK (number > 0),
  body text NOT NULL,
  anchor text NOT NULL,
  status text DEFAULT 'open' NOT NULL CHECK (status IN ('open', 'resolved')),
  revision integer DEFAULT 1 NOT NULL CHECK (revision > 0),
  author text NOT NULL,
  created_at integer NOT NULL,
  updated_at integer NOT NULL,
  UNIQUE (variant_id, number),
  FOREIGN KEY (variant_id) REFERENCES report_annotation_counters(variant_id) ON UPDATE CASCADE
);

ALTER TABLE report_variants ADD COLUMN final_revision INTEGER NOT NULL DEFAULT 0;
--> statement-breakpoint
UPDATE report_variants
SET final_revision = 1
WHERE final_status <> 'none' AND final_content IS NOT NULL AND final_content <> '';
--> statement-breakpoint
ALTER TABLE reports ADD COLUMN legacy_final_revision INTEGER NOT NULL DEFAULT 0;
--> statement-breakpoint
UPDATE reports
SET legacy_final_revision = 1
WHERE content <> '' AND NOT EXISTS (
  SELECT 1 FROM report_variants
  WHERE report_variants.report_id = reports.id AND report_variants.variant = 'personal'
);

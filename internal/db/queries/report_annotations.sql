-- name: AllocateReportAnnotationNumber :one
INSERT INTO report_annotation_counters (variant_id, report_id, last_number)
VALUES (?, ?, 1)
ON CONFLICT (variant_id) DO UPDATE SET last_number = last_number + 1
RETURNING last_number;

-- name: InsertReportAnnotation :one
INSERT INTO report_annotations (variant_id, number, body, anchor, author, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: ListReportAnnotations :many
SELECT * FROM report_annotations
WHERE variant_id = ? AND status = ?
ORDER BY number;

-- name: GetReportAnnotation :one
SELECT * FROM report_annotations
WHERE variant_id = ? AND number = ?;

-- name: DeleteReportAnnotationsByReport :exec
DELETE FROM report_annotations
WHERE variant_id IN (SELECT variant_id FROM report_annotation_counters WHERE report_id = ?);

-- name: DeleteReportAnnotationCountersByReport :exec
DELETE FROM report_annotation_counters WHERE report_id = ?;

-- name: TransferReportAnnotationScope :exec
UPDATE report_annotation_counters SET variant_id = sqlc.arg('to_variant_id')
WHERE variant_id = sqlc.arg('from_variant_id');

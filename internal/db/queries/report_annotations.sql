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

-- name: InsertReportAnnotationEntry :one
INSERT INTO report_annotation_entries (annotation_id, kind, body, author, created_at)
VALUES (?, ?, ?, ?, ?)
RETURNING *;

-- name: ListReportAnnotationEntries :many
SELECT * FROM report_annotation_entries
WHERE annotation_id = ?
ORDER BY id;

-- name: DeleteReportAnnotationReply :execrows
DELETE FROM report_annotation_entries
WHERE id = ? AND annotation_id = ? AND kind = 'reply';

-- name: GetReportAnnotationEntry :one
SELECT * FROM report_annotation_entries
WHERE id = ? AND annotation_id = ?;

-- name: UpdateReportAnnotationThread :one
UPDATE report_annotations
SET status = sqlc.arg('status'), anchor = COALESCE(sqlc.narg('anchor'), anchor),
    updated_at = sqlc.arg('updated_at'), revision = revision + 1
WHERE id = sqlc.arg('id')
RETURNING *;

-- name: DeleteReportAnnotation :exec
DELETE FROM report_annotations WHERE id = ?;

-- name: InsertReportAnnotationReference :exec
INSERT INTO report_annotation_references (annotation_id, referenced_event_id)
VALUES (?, ?);

-- name: InsertReportAnnotationReplyReference :exec
INSERT INTO report_annotation_reply_references (reply_id, referenced_event_id)
VALUES (?, ?);

-- name: ListReportAnnotationsForImpact :many
SELECT * FROM report_annotations WHERE variant_id = ? ORDER BY number;

-- name: GetReportAnnotationByID :one
SELECT * FROM report_annotations WHERE variant_id = ? AND id = ?;

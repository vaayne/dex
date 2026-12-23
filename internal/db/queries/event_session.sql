-- name: GetEventSessionSource :one
SELECT s.*, p.sources_enabled AS module_enabled
FROM sources s JOIN plugins p ON p.name = s.plugin_name
WHERE s.id = ?;

-- name: ListSortingSources :many
SELECT s.id FROM sources s JOIN plugins p ON p.name = s.plugin_name
WHERE s.enabled = 1 AND p.sources_enabled = 1 AND s.mode <> 'collect'
ORDER BY s.id;

-- name: ListUnsortedSourceEvents :many
SELECT id, CAST(received_seq AS INTEGER) AS seq,
    CAST(length(CAST(title AS BLOB)) + length(CAST(summary AS BLOB)) +
         length(CAST(source_url AS BLOB)) AS INTEGER) AS size
FROM events
WHERE source_id = @source_id AND received_seq > @consumed_seq
  AND NOT EXISTS (SELECT 1 FROM monitors m WHERE m.matched_event_id = events.id)
ORDER BY received_seq
LIMIT 50;

-- name: GetOpenSourceBatch :one
SELECT * FROM source_batches WHERE source_id = ? AND settled_at IS NULL;

-- name: GetSortingBatchByInput :one
SELECT * FROM source_batches WHERE submission_id = ?;

-- name: GetSourceBatchByReport :one
SELECT * FROM source_batches WHERE report_submission_id = ?;

-- name: LastSourceBatchEnd :one
SELECT CAST(coalesce(max(settled_at), 0) AS INTEGER) FROM source_batches WHERE source_id = ?;

-- name: InsertSortingBatch :exec
INSERT INTO source_batches(id, source_id, event_ids, last_event_seq, submission_id, created_at)
VALUES (?, ?, ?, ?, ?, ?);

-- name: RestartSortingBatch :exec
UPDATE source_batches SET submission_id = @submission_id, attempts = @attempts,
    report_event_ids = NULL, report_reason = '', last_error = ''
WHERE id = @id AND settled_at IS NULL;

-- name: SaveSortingReport :execrows
UPDATE source_batches SET report_event_ids = @report_event_ids, report_reason = @report_reason
WHERE id = @id AND settled_at IS NULL AND report_event_ids IS NULL;

-- name: FailSortingBatch :exec
UPDATE source_batches SET last_error = @last_error, report_event_ids = NULL, report_reason = ''
WHERE id = @id AND settled_at IS NULL;

-- name: StopSortingBatch :exec
UPDATE source_batches SET last_error = @last_error, report_event_ids = NULL, report_reason = ''
WHERE source_id = @source_id AND settled_at IS NULL;

-- name: FinishSortingBatch :exec
UPDATE source_batches SET settled_at = @settled_at, report_submission_id = @report_submission_id
WHERE id = @id AND settled_at IS NULL;

-- name: AdvanceSortingPosition :exec
UPDATE sources SET consumed_seq = @consumed_seq WHERE id = @id;

-- name: ListIsolatedEventSessions :many
SELECT id FROM sessions WHERE channel_key GLOB 'event:*' OR channel_key GLOB 'event-research:*';

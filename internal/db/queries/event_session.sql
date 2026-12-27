-- name: GetEventSessionEventSubscription :one
SELECT s.id, s.name, s.enabled, s.mode, s.user_id, s.account_grant, s.plugin_name, s.generation, s.interval_seconds, s.consumed_seq,
    s.bot_id AS owner_id, CAST(coalesce(s.notify_bot_id,s.bot_id) AS TEXT) AS bot_id,
    CAST(CASE WHEN s.notify_bot_id IS NULL THEN s.preferences ELSE '' END AS TEXT) AS preferences,
    CAST(CASE WHEN s.plugin_name = 'webhook' AND s.account_grant <> '' THEN 1 ELSE p.enabled END AS INTEGER) AS module_enabled
FROM event_subscriptions s JOIN plugins p ON p.name = s.plugin_name
WHERE s.id = ?;

-- name: ListSortingEventSubscriptions :many
SELECT s.id FROM event_subscriptions s JOIN plugins p ON p.name = s.plugin_name
WHERE s.enabled = 1 AND (p.enabled = 1 OR (s.plugin_name = 'webhook' AND s.account_grant <> '')) AND s.mode <> 'collect'
ORDER BY s.id;

-- name: ListUnsortedEventSubscriptionEvents :many
SELECT id, CAST(received_seq AS INTEGER) AS seq,
    CAST(length(CAST(title AS BLOB)) + length(CAST(summary AS BLOB)) +
         length(CAST(source_url AS BLOB)) AS INTEGER) AS size
FROM events
WHERE subscription_id = @subscription_id AND received_seq > @consumed_seq
  AND NOT EXISTS (SELECT 1 FROM monitors m WHERE m.matched_event_id = events.id)
ORDER BY received_seq
LIMIT 50;

-- name: GetOpenEventSubscriptionBatch :one
SELECT * FROM event_batches WHERE subscription_id = ? AND settled_at IS NULL;

-- name: GetSortingBatchByInput :one
SELECT * FROM event_batches WHERE submission_id = ?;

-- name: GetEventSubscriptionBatchByReport :one
SELECT * FROM event_batches WHERE report_submission_id = ?;

-- name: LastEventSubscriptionBatchEnd :one
SELECT CAST(coalesce(max(settled_at), 0) AS INTEGER) FROM event_batches WHERE subscription_id = ?;

-- name: InsertSortingBatch :exec
INSERT INTO event_batches(id, subscription_id, event_ids, last_event_seq, submission_id, created_at)
VALUES (?, ?, ?, ?, ?, ?);

-- name: RestartSortingBatch :exec
UPDATE event_batches SET submission_id = @submission_id, attempts = @attempts,
    report_event_ids = NULL, report_reason = '', last_error = ''
WHERE id = @id AND settled_at IS NULL;

-- name: SaveSortingReport :execrows
UPDATE event_batches SET report_event_ids = @report_event_ids, report_reason = @report_reason
WHERE id = @id AND settled_at IS NULL AND report_event_ids IS NULL;

-- name: FailSortingBatch :exec
UPDATE event_batches SET last_error = @last_error, report_event_ids = NULL, report_reason = ''
WHERE id = @id AND settled_at IS NULL;

-- name: StopSortingBatch :exec
UPDATE event_batches SET last_error = @last_error, report_event_ids = NULL, report_reason = ''
WHERE subscription_id = @subscription_id AND settled_at IS NULL
  AND submission_id IN (SELECT id FROM submissions WHERE session_id = @session_id);

-- name: FinishSortingBatch :exec
UPDATE event_batches SET settled_at = @settled_at, report_submission_id = @report_submission_id
WHERE id = @id AND settled_at IS NULL;

-- name: AdvanceSortingPosition :exec
UPDATE event_subscriptions SET consumed_seq = @consumed_seq WHERE id = @id;

-- name: ListIsolatedEventSessions :many
SELECT id FROM sessions WHERE user_id = 'owner' AND (channel_key GLOB 'event:*' OR channel_key GLOB 'event-research:*');

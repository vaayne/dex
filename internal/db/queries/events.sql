-- name: ClaimEventReceipt :execrows
INSERT INTO event_receipts (namespace, receipt_key, event_id) VALUES (?, ?, ?)
ON CONFLICT (namespace, receipt_key) DO NOTHING;

-- name: GetEventByReceipt :one
SELECT e.* FROM events e JOIN event_receipts r ON r.event_id = e.id
WHERE r.namespace = ? AND r.receipt_key = ?;

-- name: GetEventByChange :one
SELECT * FROM events WHERE namespace = ? AND change_key = ?;

-- name: SetEventReceiptTarget :exec
UPDATE event_receipts SET event_id = ? WHERE namespace = ? AND receipt_key = ?;

-- name: HoldEvent :exec
INSERT INTO event_holds (event_id, held_at) VALUES (?, ?);

-- name: ListHeldEvents :many
SELECT e.id, e.namespace, e.event_type, e.objects, CAST(coalesce(nullif(e.content, ''), nullif(e.summary, ''), e.title) AS TEXT) AS content, e.source_url, e.occurred_at,
  e.disposition, e.author_login, e.author_association, h.held_at,
  CAST(count(*) OVER () AS INTEGER) AS total
FROM event_holds h JOIN events e ON e.id = h.event_id
WHERE h.decision IS NULL AND e.user_id = @user_id ORDER BY h.held_at DESC, e.id DESC LIMIT 100;

-- name: GetEvent :one
SELECT * FROM events WHERE id = ?;

-- name: DecideEventHold :execrows
UPDATE event_holds SET decision = @decision, decided_at = @decided_at
WHERE event_id = @event_id AND decision IS NULL
  AND EXISTS (SELECT 1 FROM events e WHERE e.id = @event_id
    AND e.user_id = coalesce(nullif(CAST(@user_id AS TEXT), ''), 'owner'));

-- name: SetEventTask :exec
UPDATE events SET task_id = ? WHERE id = ?;

-- name: StoreEvent :one
-- SQLite serializes writers. Event rows stay after their display fields expire.
INSERT INTO events (
    id, subscription_id, namespace, change_key, event_type, objects, revision, content,
    source_url, occurred_at, received_at, disposition, author_login, author_association,
    trusted_bot_id, title, summary, received_seq, user_id, account_grant
)
VALUES (
    @id, @subscription_id, @namespace, @change_key, @event_type, @objects, @revision, '',
    @source_url, @occurred_at, @received_at, 'unmatched', @author_login, @author_association,
    @trusted_bot_id, @title, @summary, (SELECT coalesce(max(received_seq), 0) + 1 FROM events WHERE received_seq IS NOT NULL),
    coalesce(nullif(CAST(@user_id AS TEXT), ''), 'owner'), @account_grant
) RETURNING *;

-- name: ListEventSubscriptionEventHistory :many
SELECT * FROM events WHERE subscription_id = @subscription_id AND received_seq < coalesce(nullif(CAST(@before_seq AS INTEGER), 0), 9223372036854775807)
ORDER BY received_seq DESC LIMIT @max_rows;

-- name: ClearExpiredEventBodies :execrows
-- Pass the 30-day cutoff. Keep old events and rows held by intake, batches or Tasks.
UPDATE events SET title = '', summary = '', source_url = '', author_login = '', author_association = ''
WHERE subscription_id IS NOT NULL AND received_at <= CAST(@cutoff AS INTEGER)
  AND (title <> '' OR summary <> '' OR source_url <> '' OR author_login <> '' OR author_association <> '')
  AND task_id IS NULL AND NOT EXISTS (SELECT 1 FROM event_holds h WHERE h.event_id = events.id)
  AND NOT EXISTS (SELECT 1 FROM monitors m WHERE m.matched_event_id = events.id)
  AND NOT EXISTS (SELECT 1 FROM event_subscriptions s WHERE s.id = events.subscription_id AND events.received_seq > s.consumed_seq
    AND s.mode <> 'collect')
  AND NOT EXISTS (SELECT 1 FROM event_batches b, json_each(b.event_ids) item
    WHERE b.subscription_id = events.subscription_id AND item.value = events.id);

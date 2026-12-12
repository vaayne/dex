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

-- name: StoreEvent :exec
INSERT INTO events (id, namespace, change_key, event_type, objects, revision, content,
  source_url, occurred_at, received_at, disposition, author_login, author_association, head_observed_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'unmatched', ?, ?, ?);

-- name: HoldEvent :exec
INSERT INTO event_holds (event_id, held_at) VALUES (?, ?);

-- name: ListHeldEvents :many
SELECT e.id, e.namespace, e.event_type, e.objects, e.content, e.source_url, e.occurred_at,
  e.disposition, e.author_login, e.author_association, h.held_at,
  CAST(count(*) OVER () AS INTEGER) AS total
FROM event_holds h JOIN events e ON e.id = h.event_id
WHERE h.decision IS NULL ORDER BY h.held_at DESC, e.id DESC LIMIT 100;

-- name: GetEvent :one
SELECT * FROM events WHERE id = ?;

-- name: DecideEventHold :execrows
UPDATE event_holds SET decision = @decision, decided_at = @decided_at
WHERE event_id = @event_id AND decision IS NULL;

-- name: SetEventTask :exec
UPDATE events SET task_id = ? WHERE id = ?;

-- name: SetEventRoute :exec
UPDATE events SET task_id = ?, disposition = ? WHERE id = ?;

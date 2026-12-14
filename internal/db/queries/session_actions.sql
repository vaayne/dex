-- name: CreateSessionAction :execrows
-- A tool key that exists already queues nothing again.
INSERT INTO session_actions (key, session_id, action, args, created_at)
VALUES (@key, @session_id, @action, @args, @created_at)
ON CONFLICT (key) DO NOTHING;

-- name: GetSessionAction :one
SELECT * FROM session_actions WHERE key = ?;

-- name: ListSessionActions :many
SELECT * FROM session_actions WHERE session_id = ? ORDER BY created_at, key;

-- name: ListSessionActionSessions :many
SELECT DISTINCT session_id FROM session_actions ORDER BY session_id;

-- name: DeleteSessionAction :exec
DELETE FROM session_actions WHERE key = ?;

-- name: DeleteSessionActionsForSession :exec
-- Stop withdraws what its target has not admitted, and a queued action is such an input.
DELETE FROM session_actions WHERE session_id = ?;

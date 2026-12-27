-- name: GetOperation :one
SELECT * FROM operations WHERE user_id = @user_id AND key = @key;

-- name: CreateOperation :execrows
-- A tool caller checks the key under the writer first. A Web operation can race
-- its own retry, so a conflict returns zero rows instead of an error.
INSERT INTO operations (user_id, key, bot_id, session_id, source_request_id, action, result)
VALUES (@user_id, @key, @bot_id, @session_id, @source_request_id, @action, @result)
ON CONFLICT DO NOTHING;

-- name: LockOperations :exec
-- Take the SQLite writer before the first read of a write transaction.
UPDATE operations SET key = key WHERE 0;

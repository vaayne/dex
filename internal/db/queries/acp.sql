-- name: CreateAcpBinding :exec
INSERT INTO acp_bindings (session_id, provider_id, host_key, runner_id, cwd, instructions_digest)
VALUES (?, ?, ?, ?, ?, ?);

-- name: GetAcpBinding :one
SELECT * FROM acp_bindings WHERE session_id = ?;

-- name: DeleteAcpBinding :exec
DELETE FROM acp_bindings WHERE session_id = ?;

-- name: InvalidateAcpCursor :execrows
UPDATE acp_bindings SET seen_task = 0 WHERE session_id = ?;

-- name: ConfirmAcpCursor :execrows
UPDATE acp_bindings SET seen_task = @seen_task, needs_context = 0 WHERE session_id = @session_id;

-- name: ClaimAcpCreation :execrows
UPDATE acp_bindings SET creation_started = 1 WHERE session_id = ? AND creation_started = 0;

-- name: ConfirmAcpCreation :execrows
UPDATE acp_bindings SET external_id = @external_id
WHERE session_id = @session_id AND creation_started = 1 AND external_id IS NULL;

-- name: SetAcpProcessGroup :execrows
UPDATE acp_bindings SET process_group = @next_group
WHERE session_id = @session_id AND process_group = @prior_group;

-- name: GetAcpAttempt :one
SELECT * FROM acp_attempts WHERE submission_id = ?;

-- name: ClaimAcpAttempt :exec
INSERT INTO acp_attempts (submission_id, failure) VALUES (?, ?);

-- name: FinishAcpAttempt :execrows
UPDATE acp_attempts SET answer = @answer, failure = @failure
WHERE submission_id = @submission_id AND answer IS NULL AND failure IS NULL;

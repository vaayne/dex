-- name: CreateAcpBinding :exec
INSERT INTO acp_bindings (session_id, provider_id, host_key) VALUES (?, ?, ?);

-- name: GetAcpBinding :one
SELECT * FROM acp_bindings WHERE session_id = ?;

-- name: ListAcpBindingsByBot :many
SELECT b.session_id, b.provider_id
FROM acp_bindings b JOIN sessions s ON s.id = b.session_id
LEFT JOIN sessions p ON p.id = s.parent_id
WHERE s.bot_id = @bot_id OR p.bot_id = @bot_id;

-- name: PinAcpSession :exec
-- Save explicit settings so a later edit of the bot defaults cannot move this session.
UPDATE sessions SET model_provider = @provider_id, model_id = @model_id, runner_id = @runner_id, cwd = @cwd
WHERE id = @session_id;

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
INSERT INTO acp_attempts (submission_id) VALUES (?);

-- name: RejectAcpAttempt :exec
INSERT INTO acp_attempts (submission_id, failure) VALUES (?, ?);

-- name: FinishAcpAttempt :execrows
UPDATE acp_attempts SET answer = @answer, failure = @failure
WHERE submission_id = @submission_id AND answer IS NULL AND failure IS NULL;

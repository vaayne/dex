-- name: CreateAcpBinding :exec
INSERT INTO acp_bindings (session_id, provider_id, host_key, runner_id, cwd) VALUES (?, ?, ?, ?, ?);

-- name: GetAcpBinding :one
SELECT * FROM acp_bindings WHERE session_id = ?;

-- name: DeleteAcpBinding :exec
DELETE FROM acp_bindings WHERE session_id = ?;

-- name: SetAcpSeenInput :execrows
UPDATE acp_bindings SET seen_input = @seen_input WHERE session_id = @session_id;

-- name: SetAcpReport :execrows
UPDATE acp_bindings SET protocol_version = @protocol_version, usage_json = @usage_json, commands_json = @commands_json
WHERE session_id = @session_id;

-- name: SetAcpInstructionsHash :execrows
UPDATE acp_bindings SET instructions_hash = @instructions_hash WHERE session_id = @session_id;

-- name: ReplaceAcpSession :execrows
UPDATE acp_bindings SET external_id = NULL, seen_input = 0, creation_started = 0,
    protocol_version = 0, usage_json = '', commands_json = '', instructions_hash = ''
WHERE session_id = @session_id AND external_id = @external_id;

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

-- name: ReleaseAcpAttempt :exec
DELETE FROM acp_attempts WHERE submission_id = ? AND answer IS NULL AND failure IS NULL;

-- name: FinishAcpAttempt :execrows
UPDATE acp_attempts SET answer = @answer, failure = @failure
WHERE submission_id = @submission_id AND answer IS NULL AND failure IS NULL;

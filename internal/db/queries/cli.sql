-- name: CreateCliBinding :exec
INSERT INTO cli_bindings (session_id, provider_id, host_key, runner_id, cwd, model_id, command, runtime) VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetCliBinding :one
SELECT * FROM cli_bindings WHERE session_id = ?;

-- name: DeleteCliBinding :exec
DELETE FROM cli_bindings WHERE session_id = ?;

-- name: SetCliSeenInput :execrows
UPDATE cli_bindings SET seen_input = @seen_input WHERE session_id = @session_id;

-- name: SetCliUsage :execrows
UPDATE cli_bindings SET usage_json = @usage_json WHERE session_id = @session_id;

-- name: SetCliInstructionsHash :execrows
UPDATE cli_bindings SET instructions_hash = @instructions_hash WHERE session_id = @session_id;

-- name: ReplaceCliSession :execrows
UPDATE cli_bindings SET external_id = NULL, seen_input = 0, creation_started = 0,
    usage_json = '', instructions_hash = ''
WHERE session_id = @session_id AND external_id = @external_id;

-- name: ClaimCliCreation :execrows
UPDATE cli_bindings SET creation_started = 1 WHERE session_id = ? AND creation_started = 0;

-- name: ConfirmCliCreation :execrows
UPDATE cli_bindings SET external_id = @external_id
WHERE session_id = @session_id AND creation_started = 1 AND external_id IS NULL;

-- name: SetCliProcessGroup :execrows
UPDATE cli_bindings SET process_group = @next_group
WHERE session_id = @session_id AND process_group = @prior_group;

-- name: GetCliAttempt :one
SELECT * FROM cli_attempts WHERE submission_id = ?;

-- name: ClaimCliAttempt :exec
INSERT INTO cli_attempts (submission_id, failure) VALUES (?, ?);

-- name: FinishCliAttempt :execrows
UPDATE cli_attempts SET answer = @answer, failure = @failure
WHERE submission_id = @submission_id AND answer IS NULL AND failure IS NULL;

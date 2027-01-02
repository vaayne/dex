-- name: CreateCliBinding :exec
INSERT INTO cli_bindings (session_id, provider_id, host_key, runner_id, cwd, model_id, command, runtime) VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetCliBinding :one
SELECT * FROM cli_bindings WHERE session_id = ?;

-- name: DeleteCliBinding :exec
DELETE FROM cli_bindings WHERE session_id = ?;

-- name: SetCliSeenInput :execrows
UPDATE cli_bindings SET seen_input = @seen_input WHERE session_id = @session_id;

-- name: RestoreCliSeenInput :execrows
UPDATE cli_bindings SET seen_input = @seen_input WHERE session_id = @session_id AND provider_id = @provider_id AND external_id = @external_id AND seen_input = 0;

-- name: SetCliUsage :execrows
UPDATE cli_bindings SET usage_json = @usage_json WHERE session_id = @session_id;

-- name: SetCliInstructionsHash :execrows
UPDATE cli_bindings SET instructions_hash = @instructions_hash WHERE session_id = @session_id;

-- name: ReplaceCliSession :execrows
UPDATE cli_bindings SET external_id = NULL, seen_input = 0,
    usage_json = '', instructions_hash = ''
WHERE session_id = @session_id AND external_id = @external_id;

-- name: SetCliExternalID :execrows
UPDATE cli_bindings SET external_id = @external_id
WHERE session_id = @session_id AND external_id IS NULL;

-- name: GetCliAttempt :one
SELECT * FROM cli_attempts WHERE submission_id = ?;

-- name: ClaimCliAttempt :exec
INSERT INTO cli_attempts (submission_id, unsent) VALUES (?, 1);

-- name: DispatchCliAttempt :execrows
UPDATE cli_attempts SET unsent = 0
WHERE submission_id = ? AND unsent = 1 AND answer IS NULL AND failure IS NULL;

-- name: ResetUnsentCliAttempt :execrows
UPDATE cli_attempts SET unsent = 1
WHERE submission_id = ? AND unsent = 0 AND answer IS NULL AND failure IS NULL;

-- name: FinishCliAttempt :execrows
UPDATE cli_attempts SET unsent = 0, answer = @answer, failure = @failure
WHERE submission_id = @submission_id AND answer IS NULL AND failure IS NULL;

-- name: SetCliForkAnchor :execrows
UPDATE cli_attempts SET fork_anchor = @fork_anchor
WHERE submission_id = @submission_id;

-- name: SetCliAttemptProvider :execrows
UPDATE cli_attempts SET provider_id = @provider_id
WHERE submission_id = @submission_id AND answer IS NULL AND failure IS NULL;

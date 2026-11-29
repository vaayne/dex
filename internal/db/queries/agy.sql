-- name: LocalAgyEnabled :one
SELECT local_agy_enabled FROM system_settings WHERE id = 1;

-- name: SetLocalAgyEnabled :exec
UPDATE system_settings SET local_agy_enabled = ? WHERE id = 1;

-- name: CreateAgyBinding :exec
INSERT INTO agy_bindings (session_id, host_key) VALUES (?, ?);

-- name: GetAgyBinding :one
SELECT * FROM agy_bindings WHERE session_id = ?;

-- name: ClaimAgyCreation :execrows
UPDATE agy_bindings SET creation_started = 1 WHERE session_id = ? AND creation_started = 0;

-- name: ConfirmAgyCreation :execrows
UPDATE agy_bindings SET external_id = @external_id
WHERE session_id = @session_id AND creation_started = 1 AND external_id IS NULL;

-- name: SetAgyProcessGroup :execrows
UPDATE agy_bindings SET process_group = @next_group
WHERE session_id = @session_id AND process_group = @prior_group;

-- name: CreateAgyWebDispatch :exec
INSERT INTO agy_web_dispatches (request_id, turn_id, requested_cwd) VALUES (?, ?, ?);

-- name: GetAgyWebDispatch :one
SELECT d.requested_cwd, p.session_id AS parent_id, p.content, c.session_id AS child_id
FROM agy_web_dispatches d
JOIN submissions p ON p.id = d.request_id
JOIN submissions c ON c.id = d.turn_id
WHERE d.request_id = ?;

-- name: GetAgyAttempt :one
SELECT * FROM agy_attempts WHERE submission_id = ?;

-- name: ClaimAgyAttempt :exec
INSERT INTO agy_attempts (submission_id) VALUES (?);

-- name: FinishAgyAttempt :execrows
UPDATE agy_attempts SET answer = @answer, failure = @failure
WHERE submission_id = @submission_id AND answer IS NULL AND failure IS NULL;

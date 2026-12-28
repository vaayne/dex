-- name: GetDockerHost :one
SELECT * FROM docker_runner_hosts WHERE runner_id = ?;

-- name: ConfigureDockerHost :execrows
INSERT INTO docker_runner_hosts (runner_id, image_id, origin)
SELECT @runner_id, @image_id, @origin
WHERE EXISTS(SELECT 1 FROM docker_runner_hosts WHERE runner_id = @runner_id)
   OR NOT EXISTS(SELECT 1 FROM runner_pairing WHERE runner_id = @runner_id)
ON CONFLICT(runner_id) DO UPDATE SET image_id = excluded.image_id, origin = excluded.origin;

-- name: GetDockerRunner :one
SELECT * FROM docker_runners WHERE runner_id = ?;

-- name: ListDockerRunners :many
SELECT * FROM docker_runners ORDER BY runner_id;

-- name: PendingDockerRunners :many
SELECT * FROM docker_runners WHERE host_id = ? AND phase <> 'ready' ORDER BY runner_id;

-- name: CreateDockerRunner :exec
INSERT INTO docker_runners (runner_id, host_id, marker, phase)
VALUES (?, ?, ?, 'creating');

-- name: SetDockerContainer :exec
UPDATE docker_runners SET container_id = ? WHERE runner_id = ?;

-- name: SetDockerRunnerPhase :exec
UPDATE docker_runners SET phase = ? WHERE runner_id = ?;

-- name: RemoveDockerRunner :exec
DELETE FROM docker_runners WHERE runner_id = ?;

-- name: RemoveDockerRunnerRegistration :exec
DELETE FROM runners WHERE id = ?;

-- name: RunnerAccess :one
SELECT
    EXISTS(SELECT 1 FROM docker_runner_hosts WHERE docker_runner_hosts.runner_id = @target_id) AS management_host,
    EXISTS(SELECT 1 FROM docker_runners WHERE docker_runners.runner_id = @target_id) AS managed_target,
    CAST(coalesce((SELECT bots.runner_id FROM bots WHERE bots.id = @bot_id), '') AS TEXT) AS saved_runner_id,
    EXISTS(SELECT 1 FROM bots WHERE bots.id = @bot_id AND bots.runner_id = @target_id) AS bot_bound;

-- name: HasDockerHosts :one
SELECT EXISTS(SELECT 1 FROM docker_runner_hosts);

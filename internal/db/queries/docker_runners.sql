-- name: GetDockerHost :one
SELECT * FROM docker_runner_hosts WHERE runner_id = ?;

-- name: ListDockerHosts :many
SELECT h.runner_id, r.name, h.image_id, h.origin,
    (SELECT count(*) FROM docker_runners d WHERE d.host_id = h.runner_id) AS instance_count
FROM docker_runner_hosts h JOIN runners r ON r.id = h.runner_id
ORDER BY r.name, h.runner_id;

-- name: DockerHostCandidates :many
SELECT r.id, r.name, r.kind, r.config FROM runners r
WHERE r.kind = 'runner'
    AND NOT EXISTS (SELECT 1 FROM docker_runner_hosts h WHERE h.runner_id = r.id)
    AND NOT EXISTS (SELECT 1 FROM runner_pairing p WHERE p.runner_id = r.id)
ORDER BY r.name, r.id;

-- name: DockerRunnerHasPendingTurns :one
-- Pending includes both queued and running Turns until their result settles.
SELECT EXISTS (
    SELECT 1 FROM sessions s JOIN submissions t ON t.session_id = s.id
    JOIN bots b ON b.id = s.bot_id
    WHERE coalesce(nullif(s.runner_id, ''), b.runner_id) = @runner_id
        AND t.status = 'pending'
);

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
INSERT INTO docker_runners (runner_id, host_id, marker, phase, image_id, cpus, memory_mb, created_at)
VALUES (?, ?, ?, 'creating', ?, ?, ?, ?);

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
    EXISTS(SELECT 1 FROM docker_runners WHERE runner_id = @target_id AND phase = 'ready') AS managed_ready,
    CAST(coalesce((SELECT bots.runner_id FROM bots WHERE bots.id = @bot_id), '') AS TEXT) AS saved_runner_id,
    EXISTS(SELECT 1 FROM bots WHERE bots.id = @bot_id AND bots.runner_id = @target_id) AS bot_bound;

-- name: HasDockerHosts :one
SELECT EXISTS(SELECT 1 FROM docker_runner_hosts);

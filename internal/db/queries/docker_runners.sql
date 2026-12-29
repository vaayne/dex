-- name: GetDockerHost :one
SELECT * FROM docker_runner_hosts WHERE runner_id = ?;

-- name: ListDockerHosts :many
SELECT h.runner_id, r.name, h.image_id, h.origin,
    EXISTS(SELECT 1 FROM runner_pairing p WHERE p.runner_id = h.runner_id AND p.credential_digest <> '') AS paired,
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
VALUES (@runner_id, @image_id, @origin)
ON CONFLICT(runner_id) DO UPDATE SET image_id = excluded.image_id, origin = excluded.origin;

-- name: DeleteDockerHost :execrows
DELETE FROM docker_runner_hosts WHERE runner_id = ?;

-- name: DockerHostConversionState :one
SELECT
    EXISTS(SELECT 1 FROM docker_runner_hosts h WHERE h.runner_id = @runner_id) AS already_docker,
    EXISTS(SELECT 1 FROM runner_pairing p WHERE p.runner_id = @runner_id AND p.credential_digest <> '') AS paired,
    (SELECT count(*) FROM bots b WHERE b.runner_id = @runner_id) AS bound_bots,
    (SELECT count(*) FROM providers pr WHERE pr.runner_id = @runner_id) AS bound_providers,
    (SELECT count(*) FROM automations a WHERE a.runner_id = @runner_id) AS bound_automations,
    (SELECT count(*) FROM sessions s WHERE s.runner_id = @runner_id) AS bound_sessions,
    (SELECT count(*) FROM docker_runners d WHERE d.host_id = @runner_id) AS instance_count;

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
    EXISTS(SELECT 1 FROM docker_runners WHERE runner_id = @target_id AND phase = 'ready') AS managed_ready,
    CAST(coalesce((SELECT bots.runner_id FROM bots WHERE bots.id = @bot_id), '') AS TEXT) AS saved_runner_id,
    EXISTS(SELECT 1 FROM bots WHERE bots.id = @bot_id AND bots.runner_id = @target_id) AS bot_bound,
    EXISTS(SELECT 1 FROM task_runner_leases WHERE runner_id = @target_id) AS task_temporary;

-- name: TaskRunnerSessionAccess :one
SELECT EXISTS (
    SELECT 1 FROM task_runner_leases l
    JOIN docker_runners d ON d.runner_id = l.runner_id AND d.phase = 'ready'
    JOIN tasks t ON t.id = l.task_id AND t.generation = l.generation
    JOIN task_runner_sessions g ON g.task_id = l.task_id AND g.generation = l.generation
    JOIN sessions s ON s.id = g.session_id AND s.bot_id = g.bot_id AND s.runner_id = l.runner_id
    WHERE l.runner_id = @target_id AND g.session_id = @session_id AND g.bot_id = @bot_id
      AND t.status IN ('in_progress', 'in_review') AND t.responsible_session_id IS NOT NULL
      AND (t.assignee_bot_id = @bot_id OR EXISTS (
          SELECT 1 FROM task_runner_collaborators c WHERE c.task_id = t.id AND c.bot_id = @bot_id
      ))
);

-- name: HasDockerHosts :one
SELECT EXISTS(SELECT 1 FROM docker_runner_hosts);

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
INSERT INTO docker_runners (runner_id, host_id, marker, phase, image_id, cpus, memory_mb, created_at, idle_stop_minutes, last_activity_at)
VALUES (?, ?, ?, 'creating', ?, ?, ?, ?, ?, ?);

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
    EXISTS(SELECT 1 FROM task_docker_provisions WHERE runner_id = @target_id AND mode = 'create_docker') AS task_temporary,
    CAST(coalesce((SELECT bots.runner_id FROM bots WHERE bots.id = @bot_id), '') AS TEXT) AS saved_runner_id,
    EXISTS(SELECT 1 FROM bots WHERE bots.id = @bot_id AND bots.runner_id = @target_id) AS bot_bound;

-- name: HasDockerHosts :one
SELECT EXISTS(SELECT 1 FROM docker_runner_hosts);

-- name: TaskDockerRunnerAccess :one
SELECT EXISTS (
    SELECT 1
    FROM task_docker_provisions p
    JOIN tasks t ON t.id = p.task_id
    JOIN task_runner_sessions g ON g.task_id = t.id AND g.generation = t.generation
    JOIN sessions s ON s.id = g.session_id AND s.bot_id = g.bot_id
    WHERE p.mode = 'create_docker' AND p.runner_id = @target_id
        AND t.status IN ('in_progress', 'in_review') AND t.responsible_session_id IS NOT NULL
        AND g.session_id = @session_id AND g.bot_id = @bot_id AND g.revoked_at IS NULL
        AND (t.assignee_bot_id = g.bot_id OR EXISTS (
            SELECT 1 FROM task_runner_collaborators c WHERE c.task_id = t.id AND c.bot_id = g.bot_id
        ))
);

-- name: SetDockerStopReason :exec
UPDATE docker_runners SET stop_reason = ? WHERE runner_id = ?;

-- name: RecordDockerStart :exec
UPDATE docker_runners SET stop_reason = '', last_activity_at = ? WHERE runner_id = ?;

-- name: DockerRunnerTask :one
SELECT t.number, t.status, p.workdir
FROM task_docker_provisions p JOIN tasks t ON t.id = p.task_id
WHERE p.runner_id = @target_id AND p.mode = 'create_docker';

-- name: DockerRunnerWorkspaces :many
SELECT cwd FROM bots WHERE runner_id = CAST(@target_id AS TEXT) AND cwd <> ''
UNION
SELECT s.cwd FROM sessions s JOIN bots b ON b.id = s.bot_id
WHERE coalesce(nullif(s.runner_id, ''), b.runner_id) = CAST(@target_id AS TEXT) AND s.cwd <> ''
UNION
SELECT p.workdir FROM task_docker_provisions p
WHERE p.runner_id = CAST(@target_id AS TEXT) AND p.mode = 'create_docker' AND p.workdir <> ''
ORDER BY 1;

-- name: DockerRunnerActiveTasks :one
SELECT count(*) FROM tasks t
LEFT JOIN task_docker_provisions p ON p.task_id = t.id
LEFT JOIN sessions s ON s.id = t.responsible_session_id
LEFT JOIN bots b ON b.id = s.bot_id
WHERE t.status IN ('in_progress', 'in_review')
AND (p.runner_id = CAST(@target_id AS TEXT) OR coalesce(nullif(s.runner_id, ''), b.runner_id) = CAST(@target_id AS TEXT));

-- name: DockerRunnerActiveSessions :one
SELECT count(*) FROM sessions s
JOIN bots b ON b.id = s.bot_id
WHERE (coalesce(nullif(s.runner_id, ''), b.runner_id) = CAST(@target_id AS TEXT)
       AND EXISTS (SELECT 1 FROM submissions t WHERE t.session_id = s.id AND t.status = 'pending'))
   OR EXISTS (
       SELECT 1 FROM monitors m WHERE m.session_id = s.id
       AND coalesce(nullif(m.target_runner_id, ''), nullif(s.runner_id, ''), b.runner_id) = CAST(@target_id AS TEXT)
       AND (m.running = 1 OR m.state IN ('starting', 'running'))
   );

-- name: RecordDockerActivity :exec
UPDATE docker_runners SET last_activity_at = max(last_activity_at, @at)
WHERE runner_id = CAST(@target_id AS TEXT);

-- name: DockerRunnerHasActiveMonitors :one
SELECT EXISTS (
    SELECT 1 FROM monitors m
    JOIN sessions s ON s.id = m.session_id
    JOIN bots b ON b.id = s.bot_id
    WHERE coalesce(nullif(m.target_runner_id, ''), nullif(s.runner_id, ''), b.runner_id) = CAST(@target_id AS TEXT)
    AND (m.running = 1 OR m.state IN ('starting', 'running'))
);

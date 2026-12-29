-- name: CreateTaskEphemeralConfig :exec
INSERT INTO task_ephemeral_configs (task_id, workdir, host_id) VALUES (?, ?, ?);

-- name: HasActiveTasksForDockerHost :one
SELECT EXISTS (
    SELECT 1 FROM task_ephemeral_configs c
    JOIN tasks t ON t.id = c.task_id
    WHERE c.host_id = ? AND t.status IN ('ready', 'in_progress', 'in_review')
);

-- name: GetTaskEphemeralConfig :one
SELECT * FROM task_ephemeral_configs WHERE task_id = ?;

-- name: RememberTaskRunnerPendingWake :exec
UPDATE task_ephemeral_configs
SET pending_wake_entry_id = COALESCE(pending_wake_entry_id, CAST(@entry_id AS INTEGER))
WHERE task_id = @task_id;

-- name: ClearTaskRunnerPendingWake :exec
UPDATE task_ephemeral_configs SET pending_wake_entry_id = NULL WHERE task_id = ?;

-- name: ListDeferredTaskRunnerSteers :many
SELECT e.* FROM task_entries e
WHERE e.task_id = @task_id AND e.id >= @start_entry_id
  AND (e.id = @start_entry_id OR e.meta_json -> '$.deferredRunnerSteer' = 'true')
  AND e.kind <> 'tombstone'
  AND NOT EXISTS (SELECT 1 FROM task_entries r WHERE r.task_id = e.task_id AND r.kind = 'tombstone'
      AND CAST(json_extract(r.meta_json, '$.targetSeq') AS INTEGER) = e.seq)
ORDER BY e.id ASC;

-- name: LeastLoadedDockerHost :one
SELECT h.* FROM docker_runner_hosts h
LEFT JOIN docker_runners d ON d.host_id = h.runner_id AND d.phase IN ('creating', 'ready')
WHERE h.runner_id IN (sqlc.slice('online_hosts'))
GROUP BY h.runner_id
ORDER BY count(d.runner_id), h.runner_id LIMIT 1;

-- name: CreateTaskRunnerLease :execrows
INSERT INTO task_runner_leases (runner_id, task_id, generation)
VALUES (?, ?, ?) ON CONFLICT (task_id, generation) DO NOTHING;

-- name: GetTaskRunnerLease :one
SELECT * FROM task_runner_leases WHERE task_id = ? AND generation = ?;

-- name: TaskRunnerLeaseByRunner :one
SELECT * FROM task_runner_leases WHERE runner_id = ?;

-- name: ListTaskRunnerLeases :many
SELECT * FROM task_runner_leases ORDER BY runner_id;

-- name: RemoveTaskRunnerLease :exec
DELETE FROM task_runner_leases WHERE runner_id = ?;

-- name: UpdateTaskRunnerReviewDeadline :exec
UPDATE task_runner_leases SET review_deadline = @review_deadline
WHERE runner_id = @runner_id AND EXISTS (
    SELECT 1 FROM tasks t WHERE t.id = task_runner_leases.task_id AND t.generation = task_runner_leases.generation
    AND ((t.status = 'in_review' AND @review_deadline IS NOT NULL AND task_runner_leases.review_deadline IS NULL)
        OR (t.status <> 'in_review' AND @review_deadline IS NULL))
);

-- name: AddTaskRunnerCollaborator :exec
INSERT INTO task_runner_collaborators (task_id, bot_id, created_at)
VALUES (?, ?, ?) ON CONFLICT DO NOTHING;

-- name: ListTaskRunnerCollaborators :many
SELECT bot_id FROM task_runner_collaborators WHERE task_id = ? ORDER BY bot_id;

-- name: IsTaskRunnerCollaborator :one
SELECT EXISTS(SELECT 1 FROM task_runner_collaborators WHERE task_id = ? AND bot_id = ?);

-- name: RemoveTaskRunnerCollaborator :execrows
DELETE FROM task_runner_collaborators WHERE task_id = ? AND bot_id = ?;

-- name: RemoveTaskRunnerCollaboratorSessions :many
DELETE FROM task_runner_sessions WHERE task_id = ? AND generation = ? AND bot_id = ?
RETURNING session_id;

-- name: GrantTaskRunnerSession :exec
INSERT INTO task_runner_sessions (task_id, generation, session_id, bot_id) VALUES (?, ?, ?, ?);

-- name: TaskRunnerDeliverySession :one
SELECT s.* FROM task_runner_sessions g
JOIN task_runner_leases l ON l.task_id = g.task_id AND l.generation = g.generation
JOIN sessions s ON s.id = g.session_id AND s.bot_id = g.bot_id AND s.runner_id = l.runner_id
WHERE g.task_id = @task_id AND g.generation = @generation AND g.bot_id = @bot_id
    AND s.parent_id IS NULL
ORDER BY s.id LIMIT 1;

-- name: TaskRunnerBoundSessions :many
SELECT id FROM sessions WHERE runner_id = ? ORDER BY id;

-- name: DockerRunnerHasActiveMonitors :one
SELECT EXISTS (
    SELECT 1 FROM monitors m JOIN sessions s ON s.id = m.session_id
    WHERE (m.target_runner_id = @runner_id OR s.runner_id = @runner_id)
      AND m.state IN ('starting', 'running', 'scheduled')
);

-- name: ClearTaskRunnerResponsibility :one
UPDATE tasks SET responsible_session_id = NULL
WHERE id = ? RETURNING *;

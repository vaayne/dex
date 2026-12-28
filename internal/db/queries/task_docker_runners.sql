-- name: GetTaskDockerProvision :one
SELECT * FROM task_docker_provisions WHERE task_id = ?;

-- name: CreateTaskDockerProvision :exec
INSERT INTO task_docker_provisions (task_id, mode, host_id, name, image_id, cpus, memory_mb, repo_url, branch, workdir, idle_stop_minutes, runner_id)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: AddTaskRunnerCollaborator :exec
INSERT INTO task_runner_collaborators (task_id, bot_id, created_at)
VALUES (?, ?, ?)
ON CONFLICT DO NOTHING;

-- name: ReserveTaskDockerRunner :execrows
UPDATE task_docker_provisions SET runner_id = @runner_id
WHERE task_id = @task_id AND mode = 'create_docker' AND runner_id IS NULL;

-- name: ClearUnpreparedTaskDockerRunner :exec
UPDATE task_docker_provisions SET runner_id = NULL
WHERE runner_id = @runner_id AND mode = 'create_docker' AND provisioned_at = 0;

-- name: SetTaskDockerPrepared :execrows
UPDATE task_docker_provisions SET provisioned_at = @at
WHERE task_id = @task_id AND runner_id = @runner_id AND mode = 'create_docker';

-- name: GrantTaskRunnerSession :exec
INSERT INTO task_runner_sessions (task_id, generation, session_id, bot_id)
VALUES (?, ?, ?, ?);

-- name: TaskRunnerDeliverySession :one
SELECT s.* FROM task_runner_sessions g
JOIN sessions s ON s.id = g.session_id AND s.bot_id = g.bot_id
WHERE g.task_id = @task_id AND g.generation = @generation AND g.bot_id = @bot_id
  AND s.parent_id IS NULL AND g.revoked_at IS NULL
ORDER BY s.id LIMIT 1;

-- name: RevokeTaskRunnerGeneration :many
UPDATE task_runner_sessions SET revoked_at = @revoked_at
WHERE task_id = @task_id AND generation = @generation AND revoked_at IS NULL
RETURNING session_id;

-- name: GrantTaskRunnerChild :execrows
INSERT INTO task_runner_sessions (task_id, generation, session_id, bot_id)
SELECT t.id, t.generation, child.id, child.bot_id
FROM task_docker_provisions p JOIN tasks t ON t.id = p.task_id
JOIN sessions child ON child.id = @child_id
WHERE p.runner_id = CAST(@target_id AS TEXT) AND p.mode = 'create_docker'
AND (child.bot_id = t.assignee_bot_id OR EXISTS (
    SELECT 1 FROM task_runner_collaborators c WHERE c.task_id = t.id AND c.bot_id = child.bot_id
));

-- name: RevokeTaskRunnerSession :many
UPDATE task_runner_sessions SET revoked_at = @revoked_at
WHERE task_id = @task_id AND generation = @generation AND session_id = @session_id AND revoked_at IS NULL
RETURNING session_id;

-- name: RemoveTaskRunnerCollaborator :exec
DELETE FROM task_runner_collaborators WHERE task_id = ? AND bot_id = ?;

-- name: RevokeTaskRunnerCollaboratorSessions :many
UPDATE task_runner_sessions SET revoked_at = @revoked_at
WHERE task_id = @task_id AND generation = @generation AND bot_id = @bot_id AND revoked_at IS NULL
RETURNING session_id;

-- name: ListTaskRunnerCollaborators :many
SELECT bot_id FROM task_runner_collaborators WHERE task_id = ? ORDER BY bot_id;

-- name: ListTaskRunnerSessions :many
SELECT session_id, bot_id, revoked_at
FROM task_runner_sessions WHERE task_id = ? AND generation = ? ORDER BY session_id;

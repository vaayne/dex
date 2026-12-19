-- name: SetTaskBrief :one
UPDATE tasks SET acceptance_criteria = @acceptance_criteria,
    last_milestone_at = @at
WHERE id = @id RETURNING *;

-- name: TaskCreationSource :one
SELECT source_request_id FROM operations
WHERE action = 'new' AND json_valid(result) AND json_extract(result, '$.id') = @task_id
LIMIT 1;

-- name: TaskGrantSelection :one
SELECT c.runner_id, c.cwd FROM submissions s JOIN sessions c ON c.id = s.session_id
WHERE s.id = @source_id AND c.bot_id = @bot_id;

-- name: SetTaskResponsibility :one
UPDATE tasks SET responsible_session_id = @session_id, attention_reason = '',
    last_milestone_at = @at, next_check_at = @next_check_at
WHERE id = @id AND responsible_session_id IS NULL AND status = 'in_progress'
RETURNING *;

-- name: SessionDeliveryTask :one
-- A Session belongs to the delivery of the Task whose responsible Session is
-- this Session or one of its ancestors. A fence clears the responsible Session.
WITH RECURSIVE line(id, parent_id) AS (
    SELECT c.id, c.parent_id FROM sessions c WHERE c.id = @session_id
    UNION ALL
    SELECT p.id, p.parent_id FROM sessions p JOIN line ON p.id = line.parent_id
)
SELECT t.* FROM line JOIN tasks t ON t.responsible_session_id = line.id LIMIT 1;

-- name: TaskDeliverySession :one
-- The earliest linked top-level Session of the current Assignee Bot.
SELECT c.* FROM task_sessions s JOIN sessions c ON c.id = s.session_id
WHERE s.task_id = @task_id AND c.bot_id = @bot_id AND c.parent_id IS NULL
ORDER BY s.linked_at, c.id
LIMIT 1;

-- name: StopSupersededTaskInputs :execrows
-- Fence pending receipts bound to older Task generations. Keep task_inputs and
-- unbound chat. A stopped receipt is no longer pending, so late settlement cannot change it.
UPDATE submissions SET status = 'unanswered', reason = 'stopped', settled_at = @now
WHERE status = 'pending' AND EXISTS (
    SELECT 1 FROM task_inputs i JOIN tasks t ON t.id = i.task_id
    WHERE i.submission_id = submissions.id AND i.task_id = @task_id AND i.generation < t.generation
);

-- name: BindTaskInput :execrows
INSERT INTO task_inputs (submission_id, task_id, generation)
SELECT CAST(@id AS TEXT), t.id, t.generation FROM tasks t
WHERE t.id = @task_id AND t.generation = @generation AND t.status = 'in_progress';

-- name: ActiveTaskInput :one
-- The generation of the binding is the fence: a new generation never matches an old input.
SELECT t.* FROM task_inputs i JOIN tasks t ON t.id = i.task_id AND t.generation = i.generation
JOIN submissions s ON s.id = i.submission_id
WHERE s.id = @id AND s.session_id = @session_id AND s.status = 'pending' AND s.stop_requested = 0
    AND t.status = 'in_progress';

-- name: TaskForScopedReceipt :one
SELECT t.* FROM task_inputs i JOIN tasks t ON t.id = i.task_id AND t.generation = i.generation
WHERE i.submission_id = @id AND t.status = 'in_progress';

-- name: CountTaskWork :one
-- Independent scalar counts keep one snapshot without multiplying live work rows.
SELECT
  CAST(count(*) FILTER (WHERE s.admitted_at IS NOT NULL AND c.parent_id IS NULL) AS INTEGER) AS decisions,
  CAST(count(*) FILTER (WHERE s.admitted_at IS NOT NULL AND c.parent_id IS NOT NULL) AS INTEGER) AS workers,
  CAST(count(*) FILTER (WHERE s.admitted_at IS NULL) AS INTEGER) AS queued,
  CAST(coalesce(min(s.created_at) FILTER (WHERE s.admitted_at IS NULL), 0) AS INTEGER) AS oldest_queued_at,
  CAST(coalesce(min(s.admitted_at) FILTER (WHERE s.admitted_at IS NOT NULL), 0) AS INTEGER) AS oldest_admitted_at,
  CAST((SELECT count(*) FROM task_inputs source JOIN monitors p ON p.source_submission_id = source.submission_id
    WHERE source.task_id = @task_id AND source.generation = @generation AND p.kind = 'command'
    AND p.state IN ('starting', 'running')) AS INTEGER) AS processes,
  CAST((SELECT count(*) FROM task_inputs source JOIN monitors m ON m.source_submission_id = source.submission_id
    WHERE source.task_id = @task_id AND source.generation = @generation
    AND m.state = 'scheduled') AS INTEGER) AS monitors
FROM task_inputs i JOIN submissions s ON s.id = i.submission_id JOIN sessions c ON c.id = s.session_id
WHERE i.task_id = @task_id AND i.generation = @generation AND s.status = 'pending' AND s.stop_requested = 0
    AND s.id NOT IN (SELECT value FROM json_each(@exclude_ids));

-- name: ListTaskEventMonitors :many
SELECT m.* FROM monitors m
JOIN task_inputs i ON i.submission_id = m.source_submission_id
WHERE i.task_id = @task_id
  AND i.generation = (SELECT generation FROM tasks WHERE id = @task_id)
  AND m.kind = 'event' AND m.state = 'scheduled'
ORDER BY m.id;

-- name: ListDueTasks :many
SELECT * FROM tasks WHERE next_check_at <= @at AND status = 'in_progress'
ORDER BY next_check_at, id LIMIT 100;

-- name: SetTaskCheck :exec
UPDATE tasks SET next_check_at = CAST(sqlc.narg(next_check_at) AS INTEGER), attention_reason = @reason
WHERE tasks.id = @id AND tasks.generation = @generation;

-- name: ListTaskScopeSessions :many
-- Read it before the fence clears the responsible Session.
WITH RECURSIVE tree(id) AS (
    SELECT t.responsible_session_id FROM tasks t WHERE t.id = @task_id AND t.responsible_session_id IS NOT NULL
    UNION ALL
    SELECT c.id FROM sessions c JOIN tree ON c.parent_id = tree.id
)
SELECT CAST(id AS INTEGER) AS id FROM tree;

-- name: FenceTaskScope :one
UPDATE tasks SET generation = generation + 1, responsible_session_id = NULL,
    next_check_at = NULL, attention_reason = '', acceptance_result = ''
WHERE id = @id RETURNING *;

-- name: SetTaskAcceptance :one
UPDATE tasks SET acceptance_result = @result,
    last_milestone_at = max(last_milestone_at, CAST(@at AS INTEGER)), next_check_at = NULL, attention_reason = ''
WHERE id = @id AND generation = @generation RETURNING *;

-- name: ClearTaskAcceptance :one
UPDATE tasks SET acceptance_result = ''
WHERE id = @id AND generation = @generation RETURNING *;

-- name: TouchTaskMilestone :one
UPDATE tasks SET last_milestone_at = max(last_milestone_at, CAST(@at AS INTEGER)),
    attention_reason = CASE WHEN attention_reason = 'legacy_scope_unknown' THEN attention_reason ELSE '' END,
    next_check_at = CASE WHEN status = 'in_progress' THEN CAST(@next_check_at AS INTEGER) ELSE next_check_at END
WHERE tasks.id = @id AND tasks.generation = @generation RETURNING *;

-- name: SetTaskBrief :one
UPDATE tasks SET acceptance_criteria = @acceptance_criteria,
    last_milestone_at = @at
WHERE id = @id RETURNING *;

-- name: TaskCreationSource :one
SELECT source_request_id FROM operations
WHERE user_id = (SELECT t.user_id FROM tasks t WHERE t.id = @task_id)
  AND action = 'new' AND json_valid(result) AND json_extract(result, '$.id') = @task_id
LIMIT 1;

-- name: TaskGrantSelection :one
SELECT c.runner_id, c.cwd FROM submissions s JOIN sessions c ON c.id = s.session_id
WHERE s.id = @source_id AND c.user_id = @user_id AND c.bot_id = @bot_id;

-- name: SetTaskResponsibility :one
UPDATE tasks SET responsible_session_id = @session_id, attention_reason = '',
    last_milestone_at = @at, next_check_at = @next_check_at
WHERE id = @id AND responsible_session_id IS NULL AND status = 'in_progress'
RETURNING *;

-- name: SetTaskDeliveryGrant :exec
INSERT INTO task_delivery_grants(task_id, user_id, generation, grant)
VALUES (@task_id, @user_id, @generation, @grant)
ON CONFLICT(task_id) DO UPDATE SET generation = excluded.generation, grant = excluded.grant;

-- name: TaskDeliveryGrant :one
SELECT g.grant
FROM task_inputs i JOIN tasks t ON t.id = i.task_id AND t.generation = i.generation
JOIN task_delivery_grants g ON g.task_id = t.id AND g.user_id = t.user_id AND g.generation = i.generation
WHERE i.submission_id = @source_id AND i.user_id = @user_id;

-- name: StoredTaskRuntime :one
SELECT runtime_id FROM bot_workspaces WHERE user_id = @user_id AND bot_id = @bot_id;

-- name: AccountTranscriptSession :one
SELECT s.* FROM sessions s
WHERE s.id = @session_id AND s.user_id = @user_id AND s.bot_id = @bot_id
  AND NOT EXISTS (SELECT 1 FROM submissions x WHERE x.session_id = s.id AND x.source = 'dream');

-- name: ListAccountTaskStopPendingSessions :many
SELECT id FROM sessions WHERE abort_pending != 0;

-- name: ListAccountRecoveryAborts :many
SELECT w.runtime_id, s.execution_id
FROM sessions s JOIN bot_workspaces w ON w.user_id = s.user_id AND w.bot_id = s.bot_id
WHERE s.user_id = ? AND s.abort_pending != 0 AND s.execution_id IS NOT NULL;

-- name: SessionDeliveryTask :one
-- Delivery starts at the responsible Session or a managed fork in this generation.
-- A fork's first bound receipt keeps that scope after the receipt settles.
WITH RECURSIVE line(id, parent_id) AS (
    SELECT c.id, c.parent_id FROM sessions c WHERE c.id = @session_id
    UNION ALL
    SELECT p.id, p.parent_id FROM sessions p JOIN line ON p.id = line.parent_id
), scope AS (
    SELECT t.id AS task_id, 0 AS priority FROM line JOIN tasks t ON t.responsible_session_id = line.id
    UNION ALL
    SELECT i.task_id, 1
    FROM line JOIN submissions s ON s.session_id = line.id
    JOIN task_inputs i ON i.submission_id = s.id
    JOIN tasks t ON t.id = i.task_id AND t.generation = i.generation
    WHERE s.session_sender_id IS NOT NULL AND t.responsible_session_id IS NOT NULL
)
SELECT t.* FROM scope JOIN tasks t ON t.id = scope.task_id
ORDER BY scope.priority LIMIT 1;

-- name: HasTaskDeliveryHistory :one
-- Task wakes identify real delivery. A managed fork has a bound independent input.
SELECT EXISTS (
    SELECT 1 FROM submissions s WHERE s.session_id = @session_id
      AND (s.source = 'task' OR (s.session_sender_id IS NOT NULL AND EXISTS (
        SELECT 1 FROM task_inputs i WHERE i.submission_id = s.id
      )))
);

-- name: TaskDeliverySession :one
-- The earliest linked top-level Session of the current Assignee Bot.
-- Account delivery can only use a dedicated chat Session.
SELECT c.* FROM task_sessions s JOIN tasks t ON t.id = s.task_id
JOIN sessions c ON c.id = s.session_id AND c.user_id = t.user_id
WHERE s.task_id = @task_id AND c.bot_id = @bot_id AND c.parent_id IS NULL
  AND (CAST(@account_delivery AS INTEGER) = 0 OR c.channel_key LIKE 'chat:%')
  AND NOT EXISTS (
      SELECT 1 FROM submissions fork JOIN task_inputs i ON i.submission_id = fork.id
      WHERE fork.session_id = c.id AND fork.session_sender_id IS NOT NULL
  )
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
INSERT INTO task_inputs (submission_id, task_id, generation, user_id)
SELECT CAST(@id AS TEXT), t.id, t.generation, t.user_id FROM tasks t
WHERE t.id = @task_id AND t.generation = @generation AND (t.status = 'in_progress' OR
  (t.status = 'in_review' AND EXISTS (SELECT 1 FROM submissions s WHERE s.id = @id AND s.source = 'user' AND s.origin = 'web' AND s.user_id = t.user_id)));

-- name: BindManagedForkInput :execrows
-- The first input of a managed fork is fenced with the source Task.
INSERT INTO task_inputs (submission_id, task_id, generation, user_id)
SELECT CAST(@id AS TEXT), t.id, t.generation, t.user_id FROM tasks t
WHERE t.id = @task_id AND t.generation = @generation AND t.status IN ('in_progress', 'in_review');

-- name: ActiveTaskInput :one
-- The generation of the binding is the fence: a new generation never matches an old input.
SELECT t.* FROM task_inputs i JOIN tasks t ON t.id = i.task_id AND t.generation = i.generation
JOIN submissions s ON s.id = i.submission_id
WHERE s.id = @id AND s.session_id = @session_id AND s.status = 'pending' AND s.stop_requested = 0
    AND (t.status = 'in_progress' OR (t.status = 'in_review' AND
         (s.session_sender_id IS NOT NULL OR (s.source = 'user' AND s.origin = 'web' AND s.user_id = t.user_id))));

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
    AND m.state = 'scheduled' AND (m.kind <> 'event' OR m.wait_for = 1)) AS INTEGER) AS monitors
FROM task_inputs i JOIN submissions s ON s.id = i.submission_id JOIN sessions c ON c.id = s.session_id
WHERE i.task_id = @task_id AND i.generation = @generation AND s.status = 'pending' AND s.stop_requested = 0
    AND s.id NOT IN (SELECT value FROM json_each(@exclude_ids));

-- name: ListTaskWaitMonitors :many
SELECT m.* FROM monitors m
JOIN task_inputs i ON i.submission_id = m.source_submission_id
WHERE i.task_id = @task_id
  AND i.generation = (SELECT generation FROM tasks WHERE id = @task_id)
  AND m.wait_for = 1 AND m.state = 'scheduled'
ORDER BY m.id;

-- name: ListDueTasks :many
SELECT * FROM tasks WHERE next_check_at <= @at AND status = 'in_progress'
ORDER BY next_check_at, id LIMIT 100;

-- name: ListDueAccountTasks :many
SELECT t.* FROM tasks t JOIN task_delivery_grants g
  ON g.task_id = t.id AND g.user_id = t.user_id AND g.generation = t.generation
WHERE t.next_check_at <= @at AND t.status = 'in_progress' AND g.grant <> ''
ORDER BY t.next_check_at, t.id LIMIT 100;

-- name: SetTaskCheck :exec
UPDATE tasks SET next_check_at = CAST(sqlc.narg(next_check_at) AS INTEGER), attention_reason = @reason
WHERE tasks.id = @id AND tasks.generation = @generation;

-- name: ListTaskScopeSessions :many
-- Read it before the fence clears the responsible Session.
WITH RECURSIVE tree(id) AS (
    SELECT t.responsible_session_id FROM tasks t WHERE t.id = @task_id AND t.responsible_session_id IS NOT NULL
    UNION
    SELECT s.session_id
    FROM task_inputs i JOIN tasks t ON t.id = i.task_id AND t.generation = i.generation
    JOIN submissions s ON s.id = i.submission_id
    WHERE i.task_id = @task_id AND s.session_sender_id IS NOT NULL
    UNION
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

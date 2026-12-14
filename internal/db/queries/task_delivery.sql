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
WHERE id = @id AND responsible_session_id IS NULL AND stopped = 0 AND status = 'in_progress'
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

-- name: BindTaskInput :execrows
INSERT INTO task_inputs (submission_id, task_id, generation)
SELECT CAST(@id AS TEXT), t.id, t.generation FROM tasks t
WHERE t.id = @task_id AND t.generation = @generation AND t.stopped = 0 AND t.status = 'in_progress';

-- name: ActiveTaskInput :one
-- The generation of the binding is the fence: a new generation never matches an old input.
SELECT t.* FROM task_inputs i JOIN tasks t ON t.id = i.task_id AND t.generation = i.generation
JOIN submissions s ON s.id = i.submission_id
WHERE s.id = @id AND s.session_id = @session_id AND s.status = 'pending' AND s.stop_requested = 0
    AND t.stopped = 0 AND t.status = 'in_progress';

-- name: TaskForScopedReceipt :one
SELECT t.* FROM task_inputs i JOIN tasks t ON t.id = i.task_id AND t.generation = i.generation
WHERE i.submission_id = @id AND t.stopped = 0 AND t.status = 'in_progress';

-- name: CountTaskWork :one
-- Independent scalar counts keep one snapshot without multiplying live work rows.
SELECT
  CAST(count(*) FILTER (WHERE s.admitted_at IS NOT NULL AND c.parent_id IS NULL) AS INTEGER) AS decisions,
  CAST(count(*) FILTER (WHERE s.admitted_at IS NOT NULL AND c.parent_id IS NOT NULL) AS INTEGER) AS workers,
  CAST(count(*) FILTER (WHERE s.admitted_at IS NULL) AS INTEGER) AS queued,
  CAST((SELECT count(*) FROM task_inputs source JOIN background_commands p ON p.source_request_id = source.submission_id
    WHERE source.task_id = @task_id AND source.generation = @generation AND p.state IN ('starting', 'running')) AS INTEGER) AS processes,
  CAST((SELECT count(*) FROM task_inputs source JOIN monitors m ON m.source_submission_id = source.submission_id
    WHERE source.task_id = @task_id AND source.generation = @generation AND m.state = 'scheduled') AS INTEGER) AS monitors,
  CAST((SELECT count(*) FROM task_external_runs r WHERE r.task_id = @task_id AND r.generation = @generation
    AND r.state = 'running' AND r.lease_expires_at > @at) AS INTEGER) AS external
FROM task_inputs i JOIN submissions s ON s.id = i.submission_id JOIN sessions c ON c.id = s.session_id
WHERE i.task_id = @task_id AND i.generation = @generation AND s.status = 'pending' AND s.stop_requested = 0
    AND s.id <> @exclude_id;

-- name: ListDueTasks :many
SELECT * FROM tasks WHERE next_check_at <= @at AND stopped = 0 AND status = 'in_progress'
ORDER BY next_check_at, id LIMIT 100;

-- name: SetTaskCheck :exec
UPDATE tasks SET next_check_at = CASE WHEN CAST(sqlc.narg(next_check_at) AS INTEGER) IS NULL THEN NULL ELSE min(CAST(sqlc.narg(next_check_at) AS INTEGER),
    coalesce((SELECT min(w.deadline_at) FROM task_waits w WHERE w.task_id = tasks.id AND w.generation = tasks.generation
      AND w.closed_at IS NULL AND w.resolved_by IS NULL), CAST(sqlc.narg(next_check_at) AS INTEGER))) END, attention_reason = @reason
WHERE tasks.id = @id AND tasks.generation = @generation;

-- name: TaskRecoveryStatus :one
-- The ID encodes the Task, generation, and milestone. A withdrawn decision still
-- occupies that recovery slot even after admission removed its task_inputs binding.
SELECT status FROM submissions WHERE id = @id AND session_id = @session_id AND source = 'task';

-- name: ListTaskScopeSessions :many
-- Read it before the fence clears the responsible Session.
WITH RECURSIVE tree(id) AS (
    SELECT t.responsible_session_id FROM tasks t WHERE t.id = @task_id AND t.responsible_session_id IS NOT NULL
    UNION ALL
    SELECT c.id FROM sessions c JOIN tree ON c.parent_id = tree.id
)
SELECT CAST(id AS INTEGER) AS id FROM tree;

-- name: FenceTaskScope :one
UPDATE tasks SET generation = generation + 1, responsible_session_id = NULL, stopped = @stopped,
    next_check_at = NULL, attention_reason = '', acceptance_result = ''
WHERE id = @id RETURNING *;

-- name: CloseScopedTaskWaits :exec
UPDATE task_waits SET closed_at = @at WHERE task_id = @id AND generation = @generation AND closed_at IS NULL AND resolved_by IS NULL;

-- name: RevokeScopedTaskTokens :exec
UPDATE task_execution_tokens SET revoked_at = @at WHERE task_id = @id AND revoked_at IS NULL;

-- name: StaleScopedExternalRuns :exec
UPDATE task_external_runs SET state = 'stale', ended_at = @at WHERE task_id = @id AND state = 'running';

-- name: ExpiredTaskWaits :one
SELECT count(*) FROM task_waits WHERE task_id = @id AND generation = @generation
    AND deadline_at <= @at AND closed_at IS NULL AND resolved_by IS NULL;

-- name: SetTaskAcceptance :one
UPDATE tasks SET acceptance_result = @result,
    last_milestone_at = @at, next_check_at = NULL, attention_reason = ''
WHERE id = @id AND generation = @generation RETURNING *;

-- name: TouchTaskMilestone :one
UPDATE tasks SET last_milestone_at = max(last_milestone_at + 1, CAST(@at AS INTEGER)), attention_reason = '',
    next_check_at = min(CAST(@next_check_at AS INTEGER), coalesce((SELECT min(w.deadline_at) FROM task_waits w
      WHERE w.task_id = tasks.id AND w.generation = tasks.generation AND w.closed_at IS NULL AND w.resolved_by IS NULL),
      CAST(@next_check_at AS INTEGER)))
WHERE tasks.id = @id AND tasks.generation = @generation RETURNING *;

-- name: SupersedeTaskProgress :exec
UPDATE outbox_messages SET status = 'superseded'
WHERE topic_key = @topic_key AND status = 'pending' AND rendered_message = '';

-- name: ScheduleTaskWaitCheck :exec
UPDATE tasks SET next_check_at = min(coalesce(next_check_at, CAST(@deadline_at AS INTEGER)), CAST(@deadline_at AS INTEGER)) WHERE id = @id;

-- name: HasExternalDecisionFact :one
SELECT EXISTS (SELECT 1 FROM task_entries e JOIN task_external_runs r ON r.id = e.meta_json ->> '$.executionId'
WHERE e.id = @entry_id AND e.task_id = @task_id AND e.kind = 'execution' AND r.generation = @generation
  AND e.meta_json ->> '$.state' IN ('completed', 'failed', 'stale'));

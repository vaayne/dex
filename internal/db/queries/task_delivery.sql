-- name: SetTaskBrief :one
UPDATE tasks SET acceptance_criteria = @acceptance_criteria,
    owner_grant_ref = @owner_grant_ref, last_milestone_at = @at
WHERE id = @id RETURNING *;

-- name: TaskGrantSelection :one
SELECT c.runner_id, c.cwd FROM submissions s JOIN sessions c ON c.id = s.session_id
WHERE s.id = @source_id AND c.bot_id = @bot_id;

-- name: SetTaskResponsibility :one
UPDATE tasks SET responsible_session_id = @session_id, attention_reason = '',
    last_milestone_at = @at, next_check_at = @next_check_at
WHERE id = @id AND responsible_session_id IS NULL AND stopped = 0 AND status = 'in_progress'
RETURNING *;

-- name: ScopeTaskSession :execrows
UPDATE sessions SET scope_task_id = @task_id, scope_generation = @generation,
    scope_role = @role, scope_review_seq = @review_seq
WHERE sessions.id = @session_id AND scope_role = ''
    AND NOT EXISTS (SELECT 1 FROM automations a WHERE a.target_session_id = sessions.id);

-- name: BindScopedTaskInput :execrows
INSERT INTO task_inputs (submission_id, task_id, generation)
SELECT s.id, c.scope_task_id, c.scope_generation FROM submissions s JOIN sessions c ON c.id = s.session_id
JOIN tasks t ON t.id = c.scope_task_id AND t.generation = c.scope_generation
WHERE s.id = @id AND t.stopped = 0 AND (
    (c.scope_role = 'delivery' AND t.status = 'in_progress' AND t.responsible_session_id = c.id AND t.assignee_bot_id = c.bot_id)
    OR (c.scope_role = 'worker' AND t.status = 'in_progress')
    OR (c.scope_role = 'review' AND t.status = 'in_review' AND t.reviewer_kind = 'bot'
        AND t.reviewer_id = c.bot_id AND t.review_seq = c.scope_review_seq)
);

-- name: ActiveTaskInput :one
SELECT t.* FROM task_inputs i JOIN tasks t ON t.id = i.task_id AND t.generation = i.generation
JOIN submissions s ON s.id = i.submission_id JOIN sessions c ON c.id = s.session_id
WHERE s.id = @id AND c.id = @session_id AND s.status = 'pending' AND s.stop_requested = 0
    AND c.scope_task_id = t.id AND c.scope_generation = t.generation AND t.stopped = 0 AND (
    (c.scope_role = 'delivery' AND t.status = 'in_progress' AND t.responsible_session_id = c.id AND t.assignee_bot_id = c.bot_id)
    OR (c.scope_role = 'worker' AND t.status = 'in_progress')
    OR (c.scope_role = 'review' AND t.status = 'in_review' AND t.reviewer_kind = 'bot'
        AND t.reviewer_id = c.bot_id AND t.review_seq = c.scope_review_seq)
);

-- name: TaskForScopedReceipt :one
SELECT t.* FROM task_inputs i JOIN tasks t ON t.id = i.task_id AND t.generation = i.generation
JOIN submissions s ON s.id = i.submission_id JOIN sessions c ON c.id = s.session_id
WHERE i.submission_id = @id AND c.scope_task_id = t.id AND c.scope_generation = t.generation
    AND t.stopped = 0 AND t.status = 'in_progress';

-- name: CountTaskWork :one
-- Independent scalar counts keep one snapshot without multiplying live work rows.
SELECT
  CAST(count(*) FILTER (WHERE s.admitted_at IS NOT NULL AND c.scope_role = 'delivery') AS INTEGER) AS decisions,
  CAST(count(*) FILTER (WHERE s.admitted_at IS NOT NULL AND c.scope_role = 'worker') AS INTEGER) AS workers,
  CAST(count(*) FILTER (WHERE s.admitted_at IS NULL) AS INTEGER) AS queued,
  CAST((SELECT count(*) FROM task_inputs source JOIN background_commands p ON p.source_request_id = source.submission_id
    WHERE source.task_id = @task_id AND source.generation = @generation AND p.state IN ('starting', 'running')) AS INTEGER) AS processes,
  CAST((SELECT count(*) FROM task_inputs source JOIN monitors m ON m.source_submission_id = source.submission_id
    WHERE source.task_id = @task_id AND source.generation = @generation AND m.state = 'scheduled') AS INTEGER) AS monitors,
  CAST((SELECT count(*) FROM task_external_runs r WHERE r.task_id = @task_id AND r.generation = @generation
    AND r.state = 'running' AND r.lease_expires_at > @at) AS INTEGER) AS external
FROM task_inputs i JOIN submissions s ON s.id = i.submission_id JOIN sessions c ON c.id = s.session_id
WHERE i.task_id = @task_id AND i.generation = @generation AND s.status = 'pending' AND s.stop_requested = 0
    AND c.scope_generation = i.generation AND c.scope_task_id = i.task_id AND s.id <> @exclude_id;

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
SELECT status FROM submissions WHERE id = @id AND session_id = @session_id AND kind = 'task_wake';

-- name: ListTaskScopeSessions :many
SELECT id FROM sessions WHERE scope_task_id = @task_id AND scope_generation = @generation;

-- name: ListCurrentReviewSessions :many
SELECT id FROM sessions WHERE scope_task_id = @task_id AND scope_generation = @generation
AND scope_role = 'review' AND scope_review_seq = @review_seq;

-- name: FenceTaskScope :one
UPDATE tasks SET generation = generation + 1, responsible_session_id = NULL, stopped = @stopped,
    next_check_at = NULL, attention_reason = @reason, acceptance_result = '', checked_revision = ''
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

-- name: PriorTaskEffect :one
SELECT EXISTS (SELECT 1 FROM questions
WHERE action = 'tool' AND approval IS NOT NULL
  AND approval ->> '$.scope.taskId' = CAST(@task_id AS TEXT) AND approval ->> '$.scope.effect' = CAST(@effect AS TEXT)
  AND approval ->> '$.claimed' = 1 AND approval ->> '$.usedBy' <> CAST(@key AS TEXT));

-- name: ClaimTaskToolUse :execrows
UPDATE questions SET approval = json_set(approval, '$.claimed', 1)
WHERE id = @id AND status = 'answered' AND action = 'tool' AND approval ->> '$.usedBy' = CAST(@key AS TEXT)
    AND coalesce(approval ->> '$.claimed', 0) = 0;

-- name: TaskApprovalForCall :one
SELECT * FROM questions WHERE action = 'tool' AND approval IS NOT NULL
    AND approval ->> '$.usedBy' = CAST(@key AS TEXT) AND approval ->> '$.claimed' = 1;

-- name: SetTaskAcceptance :one
UPDATE tasks SET acceptance_result = @result, checked_revision = @checked_revision,
    last_milestone_at = @at, next_check_at = NULL, attention_reason = ''
WHERE id = @id AND generation = @generation RETURNING *;

-- name: TouchTaskMilestone :one
UPDATE tasks SET last_milestone_at = max(last_milestone_at + 1, CAST(@at AS INTEGER)), attention_reason = '',
    next_check_at = min(CAST(@next_check_at AS INTEGER), coalesce((SELECT min(w.deadline_at) FROM task_waits w
      WHERE w.task_id = tasks.id AND w.generation = tasks.generation AND w.closed_at IS NULL AND w.resolved_by IS NULL),
      CAST(@next_check_at AS INTEGER))), notice_id = ''
WHERE tasks.id = @id AND tasks.generation = @generation RETURNING *;

-- name: CurrentTaskTargetRevision :many
SELECT DISTINCT revision FROM task_waits WHERE task_id = @task_id AND generation = @generation
    AND revision <> '' AND closed_at IS NULL;

-- name: HasTaskEvidence :one
-- Source results may predate the head switch. Local verification must follow both.
SELECT EXISTS (SELECT 1 FROM task_entries e WHERE e.task_id = @task_id AND e.seq = @seq
    AND e.kind IN ('note', 'artifact', 'execution') AND e.trust <> 'external'
    AND e.seq > coalesce((SELECT max(observation.seq) FROM task_waits w
      JOIN tasks t ON t.id = w.task_id AND t.generation = w.generation
      JOIN task_entries observation ON observation.event_id = w.resolved_by AND observation.task_id = w.task_id
      WHERE w.task_id = e.task_id AND w.after_at = -w.generation AND w.closed_at IS NULL), 0)
    AND NOT EXISTS (SELECT 1 FROM task_entries boundary JOIN tasks t ON t.id = boundary.task_id
      WHERE boundary.task_id = e.task_id AND boundary.seq >= e.seq
        AND boundary.kind = 'external' AND boundary.trust = 'external'
        AND boundary.meta_json ->> '$.sourceHeadChangeGeneration' = t.generation)
    AND NOT EXISTS (SELECT 1 FROM task_entries r WHERE r.task_id = e.task_id AND r.kind = 'tombstone'
        AND r.meta_json ->> '$.targetSeq' = e.seq));

-- name: SetTaskNoticeID :exec
UPDATE tasks SET notice_id = @notice_id WHERE id = @id AND generation = @generation;

-- name: TaskNoticeState :one
SELECT status FROM outbox_messages WHERE outbox_messages.id = @id
UNION ALL SELECT 'sent' FROM web_notifications WHERE web_notifications.id = @id
LIMIT 1;

-- name: SupersedeTaskProgress :exec
UPDATE outbox_messages SET status = 'superseded'
WHERE topic_key = @topic_key AND status = 'pending' AND rendered_message = '';

-- name: ScheduleTaskWaitCheck :exec
UPDATE tasks SET next_check_at = min(coalesce(next_check_at, CAST(@deadline_at AS INTEGER)), CAST(@deadline_at AS INTEGER)) WHERE id = @id;

-- name: HasExternalDecisionFact :one
SELECT EXISTS (SELECT 1 FROM task_entries e JOIN task_external_runs r ON r.id = e.meta_json ->> '$.executionId'
WHERE e.id = @entry_id AND e.task_id = @task_id AND e.kind = 'execution' AND r.generation = @generation
  AND e.meta_json ->> '$.state' IN ('completed', 'failed', 'stale'));

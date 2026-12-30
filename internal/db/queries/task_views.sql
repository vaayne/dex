-- name: ListTasks :many
SELECT sqlc.embed(t), CAST(EXISTS (SELECT 1 FROM task_inputs i
  WHERE i.task_id = t.id AND i.generation = t.generation) AS INTEGER) AS has_inputs
FROM tasks t JOIN bots a ON a.id = t.assignee_bot_id
WHERE (t.status NOT IN ('done', 'cancelled') OR @include_closed)
  AND (CAST(@bot_id AS TEXT) = '' OR t.assignee_bot_id = @bot_id)
  AND (CAST(@project_filter AS TEXT) = '' OR (@project_filter = 'none' AND t.project_id IS NULL) OR t.project_id = @project_filter)
  AND (CAST(@keys AS TEXT) = '' OR t.number IN (SELECT value FROM json_each(@keys)))
  AND (CAST(@status_filter AS TEXT) = '' OR t.status = @status_filter)
  AND (sqlc.narg(in_review) IS NULL OR (t.status = 'in_review') = CAST(sqlc.narg(in_review) AS INTEGER))
  AND (CAST(@source AS TEXT) = '' OR EXISTS (
    SELECT 1 FROM task_objects o WHERE o.task_id = t.id
    AND (o.namespace = @source OR instr(o.namespace, @source || '/') = 1)
  ))
ORDER BY t.updated_at DESC, t.id DESC;

-- name: UpdateTaskRoles :one
UPDATE tasks SET assignee_bot_id = @assignee_bot_id
WHERE id = @id RETURNING *;

-- name: ListTaskEntries :many
SELECT e.* FROM task_entries e
WHERE e.task_id = @task_id AND e.kind <> 'tombstone'
AND NOT EXISTS (SELECT 1 FROM task_entries r WHERE r.task_id = e.task_id AND r.kind = 'tombstone'
  AND CAST(json_extract(r.meta_json, '$.targetSeq') AS INTEGER) = e.seq)
ORDER BY e.seq;

-- name: HasTaskSession :one
SELECT EXISTS (
  SELECT 1 FROM task_sessions s WHERE s.session_id = sqlc.arg(session_id)
  UNION ALL
  SELECT 1 FROM submissions s JOIN task_inputs i ON i.submission_id = s.id
  WHERE s.session_id = sqlc.arg(session_id)
);

-- name: LatestTaskReview :one
SELECT e.id, e.meta_json FROM task_entries e
WHERE e.task_id = @task_id AND e.kind = 'decision' AND e.actor_kind = 'bot'
  AND json_extract(e.meta_json, '$.reviewGeneration') = CAST(@generation AS INTEGER)
  AND NOT EXISTS (SELECT 1 FROM task_entries r WHERE r.task_id = e.task_id AND r.kind = 'tombstone'
    AND CAST(json_extract(r.meta_json, '$.targetSeq') AS INTEGER) = e.seq)
ORDER BY e.seq DESC LIMIT 1;

-- name: PlanQuestionClosed :one
SELECT EXISTS (
  SELECT 1 FROM task_entries e
  JOIN questions q ON q.id = json_extract(e.meta_json, '$.questionId')
  WHERE e.task_id = @task_id AND e.kind = 'update' AND e.actor_kind = 'system'
    AND json_extract(e.meta_json, '$.planEntryId') = CAST(@entry_id AS INTEGER)
    AND q.status <> 'open'
);

-- name: ListWorkTasks :many
-- A Task wake proves delivery after the responsibility fence. Other links
-- (including worker Sessions) must keep their own rows.
SELECT t.project_id, t.number, t.title, t.status, t.assignee_bot_id, a.name AS bot_name, t.updated_at,
  t.responsible_session_id, t.created_at, t.attention_reason,
  CAST(coalesce((
    SELECT max(s.admitted_at)
    FROM task_inputs i JOIN submissions s ON s.id = i.submission_id
    WHERE i.task_id = t.id AND i.generation = t.generation
      AND s.status = 'pending' AND s.stop_requested = 0 AND s.admitted_at IS NOT NULL
  ), 0) AS INTEGER) AS running_at,
  CAST(coalesce((
    SELECT max(s.created_at)
    FROM task_inputs i JOIN submissions s ON s.id = i.submission_id
    WHERE i.task_id = t.id AND i.generation = t.generation
      AND s.status = 'pending' AND s.stop_requested = 0 AND s.admitted_at IS NULL
  ), 0) AS INTEGER) AS queued_at,
  CAST(coalesce((
    SELECT max(m.created_at)
    FROM task_inputs i JOIN monitors m ON m.source_submission_id = i.submission_id
    WHERE i.task_id = t.id AND i.generation = t.generation
      AND m.wait_for = 1 AND m.state = 'scheduled'
  ), 0) AS INTEGER) AS wait_at,
  CAST(coalesce((
    SELECT min(q.created_at)
    FROM task_inputs i JOIN questions q ON q.source_submission_id = i.submission_id
    JOIN submissions s ON s.id = i.submission_id
    WHERE i.task_id = t.id AND i.generation = t.generation
      AND q.status = 'open' AND s.status = 'done'
  ), 0) AS INTEGER) AS question_at,
  CAST(coalesce((
    SELECT max(coalesce(nullif(m.process_started_at, 0), m.created_at))
    FROM task_inputs i JOIN monitors m ON m.source_submission_id = i.submission_id
    WHERE i.task_id = t.id AND i.generation = t.generation AND m.kind = 'command'
      AND m.state IN ('starting','running')
  ), 0) AS INTEGER) AS monitor_at,
  CAST(coalesce((
    SELECT e.created_at FROM task_entries e
    WHERE e.task_id = t.id AND e.kind = 'decision' AND e.actor_kind = 'bot'
      AND json_extract(e.meta_json, '$.reviewGeneration') = t.generation
      AND NOT EXISTS (SELECT 1 FROM task_entries r WHERE r.task_id = e.task_id AND r.kind = 'tombstone'
        AND CAST(json_extract(r.meta_json, '$.targetSeq') AS INTEGER) = e.seq)
    ORDER BY e.seq DESC LIMIT 1
  ), 0) AS INTEGER) AS review_at,
  CAST(coalesce(t.responsible_session_id, (
    SELECT s.session_id FROM task_inputs i JOIN submissions s ON s.id = i.submission_id
    JOIN sessions c ON c.id = s.session_id
    WHERE i.task_id = t.id AND s.source = 'task' AND c.bot_id = t.assignee_bot_id
    ORDER BY i.generation DESC, s.created_at DESC LIMIT 1
  ), 0) AS INTEGER) AS delivery_id,
  -- Match Work.State: live inputs and processes precede attention, then blockers.
  CAST(t.status = 'in_progress' AND (
    NOT EXISTS (SELECT 1 FROM task_inputs i WHERE i.task_id=t.id AND i.generation=t.generation)
    OR (
      (t.responsible_session_id IS NULL OR NOT EXISTS (
        SELECT 1 FROM task_inputs i JOIN submissions s ON s.id=i.submission_id
        WHERE i.task_id=t.id AND i.generation=t.generation AND s.status='pending' AND s.stop_requested=0
      ) AND NOT EXISTS (
        SELECT 1 FROM task_inputs i JOIN monitors m ON m.source_submission_id=i.submission_id
        WHERE i.task_id=t.id AND i.generation=t.generation AND m.kind='command' AND m.state IN ('starting','running')
      ))
      AND (t.attention_reason NOT IN ('','delayed') OR NOT EXISTS (
        SELECT 1 FROM task_inputs i JOIN monitors m ON m.source_submission_id=i.submission_id
        WHERE i.task_id=t.id AND i.generation=t.generation AND m.wait_for=1 AND m.state='scheduled'
      ) AND NOT EXISTS (
        SELECT 1 FROM task_inputs i JOIN questions q ON q.source_submission_id=i.submission_id
        JOIN submissions s ON s.id=i.submission_id
        WHERE i.task_id=t.id AND i.generation=t.generation AND q.status='open' AND s.status='done'
      ))
    )
  ) AS INTEGER) AS needs_attention
FROM tasks t JOIN bots a ON a.id=t.assignee_bot_id
WHERE (CAST(@active_only AS INTEGER) = 0 OR t.status IN ('in_progress','in_review'))
  AND (CAST(@bot_id AS TEXT)='' OR t.assignee_bot_id=@bot_id)
ORDER BY t.updated_at DESC, t.id DESC;

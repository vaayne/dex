-- name: ListTasks :many
SELECT sqlc.embed(t), CAST(EXISTS (SELECT 1 FROM task_inputs i
  WHERE i.task_id = t.id AND i.generation = t.generation) AS INTEGER) AS has_inputs,
  -- Only a Task wake proves delivery. Ordinary links and worker inputs also survive a stop.
  CAST(CASE WHEN t.responsible_session_id IS NULL THEN coalesce((
    SELECT s.session_id FROM task_inputs i JOIN submissions s ON s.id = i.submission_id
    JOIN sessions c ON c.id = s.session_id
    WHERE i.task_id = t.id AND s.source = 'task' AND c.bot_id = t.assignee_bot_id
    ORDER BY i.generation DESC, s.created_at DESC LIMIT 1
  ), 0) ELSE 0 END AS INTEGER) AS previous_delivery_session_id
FROM tasks t JOIN bots a ON a.id = t.assignee_bot_id
WHERE (t.status NOT IN ('done', 'cancelled') OR @include_closed)
  AND (CAST(@bot_id AS TEXT) = '' OR t.assignee_bot_id = @bot_id)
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

-- name: ListTasks :many
SELECT sqlc.embed(t), CAST(EXISTS (SELECT 1 FROM task_inputs i
  WHERE i.task_id = t.id AND i.generation = t.generation) AS INTEGER) AS has_inputs
FROM tasks t JOIN bots a ON a.id = t.assignee_bot_id
WHERE (t.status NOT IN ('done', 'cancelled') OR @include_closed)
  AND (CAST(@bot_id AS TEXT) = '' OR t.assignee_bot_id = @bot_id)
  AND (CAST(@owner_bot_id AS TEXT) = '' OR (CASE WHEN t.project_id IS NOT NULL THEN 'coordinator' ELSE coalesce(t.owner_bot_id, t.assignee_bot_id) END) = @owner_bot_id)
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
UPDATE tasks SET assignee_bot_id = @assignee_bot_id,
  owner_bot_id = CASE WHEN project_id IS NULL THEN coalesce(owner_bot_id, assignee_bot_id) END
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
WITH pending_inputs AS (
  SELECT i.task_id, i.generation,
    max(CASE WHEN s.admitted_at IS NOT NULL THEN s.admitted_at END) AS running_at,
    max(CASE WHEN s.admitted_at IS NULL THEN s.created_at END) AS queued_at
  FROM submissions s
  JOIN task_inputs i ON i.submission_id = s.id
  WHERE s.status = 'pending' AND s.stop_requested = 0
  GROUP BY i.task_id, i.generation
),
active_monitors AS (
  SELECT i.task_id, i.generation,
    max(CASE WHEN m.wait_for = 1 AND m.state = 'scheduled' THEN m.created_at END) AS wait_at,
    max(CASE WHEN m.kind = 'command' AND m.state IN ('starting', 'running')
      THEN coalesce(nullif(m.process_started_at, 0), m.created_at) END) AS monitor_at,
    max(CASE WHEN m.wait_for = 1 AND m.state = 'scheduled' THEN 1 ELSE 0 END) AS has_wait_monitor,
    max(CASE WHEN m.kind = 'command' AND m.state IN ('starting', 'running') THEN 1 ELSE 0 END) AS has_running_monitor
  FROM monitors m
  JOIN task_inputs i ON i.submission_id = m.source_submission_id
  WHERE m.state IN ('scheduled', 'starting', 'running')
  GROUP BY i.task_id, i.generation
),
open_questions AS (
  SELECT i.task_id, i.generation, min(q.created_at) AS question_at
  FROM questions q
  JOIN task_inputs i ON i.submission_id = q.source_submission_id
  JOIN submissions s ON s.id = i.submission_id
  WHERE q.status = 'open' AND s.status = 'done'
  GROUP BY i.task_id, i.generation
),
task_deliveries AS (
  SELECT task_id, bot_id, session_id
  FROM (
    SELECT i.task_id, c.bot_id, s.session_id,
      row_number() OVER (PARTITION BY i.task_id, c.bot_id ORDER BY i.generation DESC, s.created_at DESC) AS rn
    FROM submissions s
    CROSS JOIN task_inputs i ON i.submission_id = s.id
    JOIN tasks t ON t.id = i.task_id
    JOIN sessions c ON c.id = s.session_id
    WHERE s.source = 'task' AND c.parent_id IS NULL AND c.project_id IS t.project_id
  )
  WHERE rn = 1
)
SELECT t.project_id, t.number, t.title, t.status, t.assignee_bot_id, t.owner_bot_id, a.name AS bot_name, t.updated_at,
  t.responsible_session_id, t.created_at, t.attention_reason,
  CAST(coalesce(pi.running_at, 0) AS INTEGER) AS running_at,
  CAST(coalesce(pi.queued_at, 0) AS INTEGER) AS queued_at,
  CAST(coalesce(am.wait_at, 0) AS INTEGER) AS wait_at,
  CAST(coalesce(oq.question_at, 0) AS INTEGER) AS question_at,
  CAST(coalesce(am.monitor_at, 0) AS INTEGER) AS monitor_at,
  CAST(CASE WHEN t.status = 'in_review' THEN coalesce((
    SELECT e.created_at FROM task_entries e
    WHERE e.task_id = t.id AND e.kind = 'decision' AND e.actor_kind = 'bot'
      AND json_extract(e.meta_json, '$.reviewGeneration') = t.generation
      AND NOT EXISTS (SELECT 1 FROM task_entries r WHERE r.task_id = e.task_id AND r.kind = 'tombstone'
        AND CAST(json_extract(r.meta_json, '$.targetSeq') AS INTEGER) = e.seq)
    ORDER BY e.seq DESC LIMIT 1
  ), 0) ELSE 0 END AS INTEGER) AS review_at,
  CAST(coalesce(rs.id, td.session_id, 0) AS INTEGER) AS delivery_id,
  -- Match Work.State: live inputs and processes precede attention, then blockers.
  CAST(t.status = 'in_progress' AND (
    NOT EXISTS (SELECT 1 FROM task_inputs i WHERE i.task_id=t.id AND i.generation=t.generation)
    OR (
      (t.responsible_session_id IS NULL OR (pi.task_id IS NULL AND coalesce(am.has_running_monitor, 0) = 0))
      AND (t.attention_reason NOT IN ('','delayed') OR (coalesce(am.has_wait_monitor, 0) = 0 AND oq.task_id IS NULL))
    )
  ) AS INTEGER) AS needs_attention
FROM tasks t
JOIN bots a ON a.id = t.assignee_bot_id
LEFT JOIN pending_inputs pi ON pi.task_id = t.id AND pi.generation = t.generation
LEFT JOIN active_monitors am ON am.task_id = t.id AND am.generation = t.generation
LEFT JOIN open_questions oq ON oq.task_id = t.id AND oq.generation = t.generation
LEFT JOIN sessions rs ON rs.id = t.responsible_session_id AND rs.project_id IS t.project_id AND rs.bot_id = t.assignee_bot_id
LEFT JOIN task_deliveries td ON td.task_id = t.id AND td.bot_id = t.assignee_bot_id
WHERE (CAST(@active_only AS INTEGER) = 0 OR t.status IN ('in_progress','in_review'))
  AND (CAST(@bot_id AS TEXT) = '' OR t.assignee_bot_id = @bot_id)
ORDER BY t.updated_at DESC, t.id DESC;

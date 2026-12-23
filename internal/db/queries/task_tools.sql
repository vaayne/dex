-- name: ListBotTasks :many
-- Pre-filter by the authorized receipt for scoped callers and by visible relation before the limit.
SELECT t.* FROM tasks t JOIN bots a ON a.id = t.assignee_bot_id
WHERE (CAST(@scoped_task_id AS TEXT) = '' OR t.id = @scoped_task_id)
AND t.assignee_bot_id = @bot_id
AND (CAST(@status_filter AS TEXT) = 'all' OR t.status = @status_filter
  OR (@status_filter = 'open' AND t.status NOT IN ('done', 'cancelled')))
ORDER BY t.updated_at DESC, t.id DESC LIMIT 50;

-- name: GetTaskByNumber :one
SELECT t.* FROM tasks t JOIN bots a ON a.id = t.assignee_bot_id
WHERE t.number = ?;

-- name: HasTaskTitleEntry :one
SELECT EXISTS (SELECT 1 FROM task_entries
  WHERE task_id = @task_id AND kind = 'status' AND trust <> 'external' AND content = @title);

-- name: ListTaskSessions :many
-- The state is the outcome of the latest turn of a top-level delivery Session,
-- or the latest parent turn of a linked child Session.
SELECT c.id AS session_id, c.bot_id, a.name AS bot_name, c.title, s.linked_at,
  CAST(coalesce((SELECT CASE
      WHEN p.status = 'pending' AND (c.abort_pending = 0 OR (p.source = 'task' AND EXISTS (
        SELECT 1 FROM task_inputs i JOIN tasks t ON t.id = i.task_id
        WHERE i.submission_id = p.id AND t.id = s.task_id AND i.generation = t.generation
          AND t.status = 'in_progress' AND t.responsible_session_id = c.id)))
        THEN 'running'
      WHEN p.status = 'pending' THEN 'cancelled' WHEN p.status = 'done' THEN 'completed'
      WHEN p.reason IN ('stopped', 'aborted', 'withdrawn', 'reset') THEN 'cancelled' ELSE 'failed' END
    FROM submissions p WHERE p.session_id = c.id AND (c.parent_id IS NULL OR p.source = 'parent') ORDER BY p.rowid DESC LIMIT 1), 'running') AS TEXT) AS state
FROM task_sessions s JOIN sessions c ON c.id = s.session_id JOIN bots a ON a.id = c.bot_id
WHERE s.task_id = @task_id
ORDER BY s.linked_at, c.id;

-- name: LinkTaskSession :execrows
-- A replay keeps the original timestamp.
INSERT INTO task_sessions (task_id, session_id, linked_at) VALUES (@task_id, @session_id, @linked_at)
ON CONFLICT DO NOTHING;

-- name: ListTaskTimeline :many
SELECT en.id, en.seq, en.kind, en.actor_kind, en.actor_bot_id, en.actor_execution_id,
  CAST(CASE WHEN en.trust = 'external' THEN '' ELSE en.content END AS TEXT) AS content,
  en.created_at, en.trust, en.meta_json,
  CAST(coalesce(ev.event_type, '') AS TEXT) AS event_type, CAST(coalesce(ev.source_url, '') AS TEXT) AS source_url,
  CAST(coalesce(ev.author_association, '') AS TEXT) AS author_association,
  CAST(CASE WHEN CAST(@bootstrap AS INTEGER) = 1 AND en.kind IN ('brief', 'decision') THEN 0 ELSE 1 END AS INTEGER) AS priority,
  CAST(CASE WHEN CAST(@bootstrap AS INTEGER) = 1 THEN -en.seq ELSE en.seq END AS INTEGER) AS sort_seq
FROM task_entries en LEFT JOIN events ev ON ev.id = en.event_id
WHERE en.task_id = @task_id AND en.seq > @after_seq AND en.kind <> 'tombstone'
AND (json_array_length(CAST(@kinds AS TEXT)) = 0 OR en.kind IN (SELECT value FROM json_each(@kinds)))
AND NOT EXISTS (SELECT 1 FROM task_entries r WHERE r.task_id = en.task_id AND r.kind = 'tombstone'
  AND CAST(json_extract(r.meta_json, '$.targetSeq') AS INTEGER) = en.seq)
ORDER BY priority, sort_seq
LIMIT @max_rows;

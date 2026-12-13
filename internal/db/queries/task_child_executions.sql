-- name: ProjectTaskChildSession :exec
-- Only an existing link with a bound turn supplies a row for the upsert.
INSERT INTO task_sessions (id, task_id, bot_id, session_id, is_primary, started_at, turn_request_id, state, ended_at)
SELECT link.id, link.task_id, link.bot_id, link.session_id, link.is_primary, link.started_at, s.id,
    CASE WHEN s.status = 'pending' THEN 'running' WHEN s.status = 'done' THEN 'completed'
      WHEN s.reason IN ('stopped', 'aborted', 'withdrawn', 'reset') THEN 'cancelled' ELSE 'failed' END,
    s.settled_at
FROM sessions c JOIN submissions s ON s.session_id = c.id
JOIN task_inputs i ON i.submission_id = s.id AND i.task_id = c.scope_task_id AND i.generation = c.scope_generation
JOIN task_sessions link ON link.session_id = c.id AND link.task_id = i.task_id
WHERE c.id = @session_id AND c.is_child = 1 AND c.scope_generation <> 0 AND s.kind = 'message' AND s.parent_request_id IS NOT NULL
ORDER BY s.rowid DESC LIMIT 1
ON CONFLICT(id) DO UPDATE SET turn_request_id = excluded.turn_request_id, state = excluded.state, ended_at = excluded.ended_at;

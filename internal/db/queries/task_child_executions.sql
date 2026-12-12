-- name: ProjectTaskChildSession :exec
-- Project the latest actually bound delegation, not a historical Session link.
UPDATE task_sessions
SET (turn_request_id, state, ended_at) = (
    SELECT s.id, CASE
      WHEN s.status = 'pending' THEN 'running'
      WHEN s.status = 'done' THEN 'completed'
      WHEN s.reason IN ('stopped', 'aborted', 'withdrawn', 'reset') THEN 'cancelled'
      ELSE 'failed' END, s.settled_at
    FROM sessions c JOIN submissions s ON s.session_id = c.id
    JOIN task_inputs i ON i.submission_id = s.id AND i.task_id = c.scope_task_id AND i.generation = c.scope_generation
    WHERE c.id = task_sessions.session_id AND c.scope_role = 'worker' AND s.kind = 'message' AND s.parent_request_id IS NOT NULL
    ORDER BY s.rowid DESC LIMIT 1
)
WHERE task_sessions.session_id = @session_id AND EXISTS (
    SELECT 1 FROM sessions c JOIN submissions s ON s.session_id = c.id
    JOIN task_inputs i ON i.submission_id = s.id AND i.task_id = c.scope_task_id AND i.generation = c.scope_generation
    WHERE c.id = task_sessions.session_id AND c.scope_role = 'worker' AND c.scope_task_id = task_sessions.task_id
      AND s.kind = 'message' AND s.parent_request_id IS NOT NULL
);

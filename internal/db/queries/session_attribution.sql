-- name: ListSessionAttributionNodes :many
-- Load requested Sessions and all reachable ancestors in one batch (cycle-safe).
WITH RECURSIVE walk(id, parent_id, depth, path) AS (
    SELECT c.id, c.parent_id, 0, ',' || c.id || ','
    FROM sessions c
    WHERE c.id IN (SELECT CAST(value AS INTEGER) FROM json_each(@ids))
    UNION ALL
    SELECT p.id, p.parent_id, w.depth + 1, w.path || p.id || ','
    FROM sessions p
    JOIN walk w ON p.id = w.parent_id
    WHERE w.depth < 32 AND instr(w.path, ',' || p.id || ',') = 0
),
ids AS (
    SELECT DISTINCT id FROM walk
)
SELECT c.id, c.bot_id, c.project_id, c.parent_id, c.channel_key,
       CAST(CASE
           WHEN c.channel_key = 'main' OR (c.bot_id = 'coordinator' AND c.project_id IS NOT NULL AND c.channel_key = 'project:' || c.project_id)
           THEN EXISTS (SELECT 1 FROM main_sessions m WHERE m.id = c.id)
           ELSE 0
       END AS INTEGER) AS is_valid_main
FROM ids
JOIN sessions c ON c.id = ids.id;

-- name: ListSessionAttributionTasks :many
-- Return direct active and historical Task links on the given Session IDs in one batch.
-- Materializing target and driving each branch with CROSS JOIN ensures SQLite uses
-- live_task_responsible_session, task_sessions_session, and submissions_session_* indexes.
WITH target(id) AS MATERIALIZED (
    SELECT DISTINCT CAST(value AS INTEGER) FROM json_each(@ids)
),
links AS (
    SELECT t.responsible_session_id AS session_id, t.id AS task_id,
           0 AS priority, t.updated_at AS sort_at, 'responsible' AS link_kind
    FROM target tg
    CROSS JOIN tasks t ON t.responsible_session_id = tg.id
    WHERE t.responsible_session_id IS NOT NULL
      AND t.status IN ('backlog', 'ready', 'in_progress', 'in_review')
    UNION ALL
    SELECT s.session_id, t.id AS task_id,
           1 AS priority, s.created_at AS sort_at, 'managed_fork_active' AS link_kind
    FROM target tg
    CROSS JOIN submissions s ON s.session_id = tg.id
    JOIN task_inputs i ON i.submission_id = s.id
    JOIN tasks t ON t.id = i.task_id AND t.generation = i.generation
    WHERE s.session_sender_id IS NOT NULL AND t.responsible_session_id IS NOT NULL
    UNION ALL
    SELECT ts.session_id, ts.task_id,
           2 AS priority, ts.linked_at AS sort_at, 'task_session' AS link_kind
    FROM target tg
    CROSS JOIN task_sessions ts ON ts.session_id = tg.id
    UNION ALL
    SELECT s.session_id, i.task_id,
           3 AS priority, s.created_at AS sort_at, 'managed_fork_history' AS link_kind
    FROM target tg
    CROSS JOIN submissions s ON s.session_id = tg.id
    JOIN task_inputs i ON i.submission_id = s.id
    WHERE s.session_sender_id IS NOT NULL
)
SELECT l.session_id, CAST(l.priority AS INTEGER) AS priority, CAST(l.sort_at AS INTEGER) AS sort_at,
       CAST(l.link_kind AS TEXT) AS link_kind,
       t.id AS task_id, t.number AS task_number, t.title AS task_title,
       t.project_id AS task_project_id, t.assignee_bot_id, t.owner_bot_id, t.status AS task_status
FROM links l
CROSS JOIN tasks t ON t.id = l.task_id
ORDER BY l.session_id, l.priority ASC, l.sort_at DESC, t.id DESC;

-- +goose Up
-- tasks.responsible_session_id is the only binding of a Task to its delivery.
-- A Session belongs to a delivery through that column and its parent_id
-- chain, so the copied scope columns on sessions go. task_sessions keeps only
-- the history of linked Sessions; the primary flag and the projected turn
-- state go, and readers derive the state from the latest parent turn.
DROP INDEX task_scoped_sessions;
ALTER TABLE sessions DROP COLUMN scope_generation;
ALTER TABLE sessions DROP COLUMN scope_task_id;

CREATE TABLE task_sessions_new (
  task_id TEXT NOT NULL REFERENCES tasks(id),
  session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  linked_at INTEGER NOT NULL,
  PRIMARY KEY (task_id, session_id)
) STRICT;
INSERT INTO task_sessions_new (task_id, session_id, linked_at)
SELECT task_id, session_id, min(started_at) FROM task_sessions GROUP BY task_id, session_id;
DROP TABLE task_sessions;
ALTER TABLE task_sessions_new RENAME TO task_sessions;
CREATE INDEX task_sessions_session ON task_sessions (session_id);

-- +goose Down
CREATE TABLE task_sessions_old (
  id TEXT PRIMARY KEY,
  task_id TEXT NOT NULL REFERENCES tasks(id),
  bot_id TEXT NOT NULL REFERENCES bots(id),
  session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  turn_request_id TEXT NOT NULL DEFAULT '',
  is_primary INTEGER NOT NULL DEFAULT 0 CHECK (is_primary IN (0, 1)),
  state TEXT NOT NULL DEFAULT 'running' CHECK (state IN ('running', 'completed', 'failed', 'cancelled')),
  started_at INTEGER NOT NULL,
  ended_at INTEGER
) STRICT;
-- The earliest link of each Task becomes primary again.
INSERT INTO task_sessions_old (id, task_id, bot_id, session_id, is_primary, started_at)
SELECT 'session:' || l.task_id || ':' || l.session_id, l.task_id, c.bot_id, l.session_id,
  NOT EXISTS (SELECT 1 FROM task_sessions o WHERE o.task_id = l.task_id
    AND (o.linked_at < l.linked_at OR o.linked_at = l.linked_at AND o.session_id < l.session_id)),
  l.linked_at
FROM task_sessions l JOIN sessions c ON c.id = l.session_id;
DROP TABLE task_sessions;
ALTER TABLE task_sessions_old RENAME TO task_sessions;
CREATE UNIQUE INDEX task_sessions_link ON task_sessions (task_id, session_id);
CREATE UNIQUE INDEX task_sessions_primary ON task_sessions (task_id) WHERE is_primary = 1;
CREATE INDEX task_sessions_session ON task_sessions (session_id);
CREATE INDEX task_sessions_task ON task_sessions (task_id, is_primary DESC, started_at, id);

ALTER TABLE sessions ADD COLUMN scope_task_id TEXT REFERENCES tasks(id) ON DELETE SET NULL;
ALTER TABLE sessions ADD COLUMN scope_generation INTEGER NOT NULL DEFAULT 0;
-- Only the current deliveries can be restored. Retired Sessions stay unscoped.
WITH RECURSIVE tree(id, task_id, generation) AS (
  SELECT responsible_session_id, id, generation FROM tasks WHERE responsible_session_id IS NOT NULL
  UNION ALL
  SELECT c.id, tree.task_id, tree.generation FROM sessions c JOIN tree ON c.parent_id = tree.id
)
UPDATE sessions SET
  scope_task_id = (SELECT task_id FROM tree WHERE tree.id = sessions.id),
  scope_generation = (SELECT generation FROM tree WHERE tree.id = sessions.id)
WHERE id IN (SELECT id FROM tree);
CREATE INDEX task_scoped_sessions ON sessions (scope_task_id, scope_generation) WHERE scope_task_id IS NOT NULL;

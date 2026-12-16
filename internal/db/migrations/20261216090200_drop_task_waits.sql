-- +goose Up
-- A Task that waited on a task_waits row loses that wait. Make it due so the
-- next reconcile acts on its actual work state. A Task without a check time
-- already needs attention; reconcile skips it without clearing the time, so
-- leave it.
UPDATE tasks SET next_check_at = 0
WHERE status = 'in_progress'
  AND next_check_at IS NOT NULL
  AND id IN (SELECT task_id FROM task_waits WHERE resolved_by IS NULL);

DROP TABLE task_waits;

-- +goose Down
-- Removed task_waits rows cannot be restored.
CREATE TABLE task_waits (
  id INTEGER PRIMARY KEY,
  task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  namespace TEXT NOT NULL,
  object_type TEXT NOT NULL,
  object_key TEXT NOT NULL,
  event_type TEXT NOT NULL,
  revision TEXT NOT NULL,
  after_at INTEGER NOT NULL,
  resolved_by TEXT REFERENCES events(id),
  alert INTEGER NOT NULL DEFAULT 0 CHECK (alert IN (0, 1)),
  closed_at INTEGER,
  generation INTEGER NOT NULL DEFAULT 0,
  deadline_at INTEGER,
  UNIQUE (task_id, namespace, object_type, object_key, event_type, revision, after_at)
) STRICT;
CREATE INDEX task_waits_open ON task_waits(task_id, namespace, object_type, object_key, event_type)
WHERE resolved_by IS NULL AND closed_at IS NULL;

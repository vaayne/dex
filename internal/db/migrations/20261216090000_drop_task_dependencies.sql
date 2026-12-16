-- +goose Up
-- A Task that waited on a dependency loses that gate. Make it due so the next
-- reconcile acts on its actual work state. A Task without a check time already
-- needs attention; reconcile skips it without clearing the time, so leave it.
UPDATE tasks SET next_check_at = 0
WHERE status = 'in_progress' AND next_check_at IS NOT NULL
  AND id IN (SELECT task_id FROM task_dependencies);

DROP TABLE task_dependencies;
DROP INDEX tasks_parent;
ALTER TABLE tasks DROP COLUMN parent_task_id;
ALTER TABLE tasks DROP COLUMN authorized_by_root_id;

-- +goose Down
-- The split hierarchy and the dependency edges do not come back.
ALTER TABLE tasks ADD COLUMN authorized_by_root_id TEXT REFERENCES "tasks"(id);
ALTER TABLE tasks ADD COLUMN parent_task_id TEXT REFERENCES "tasks"(id);
CREATE INDEX tasks_parent ON tasks(parent_task_id);
CREATE TABLE task_dependencies (
  task_id TEXT NOT NULL REFERENCES "tasks"(id),
  depends_on_task_id TEXT NOT NULL REFERENCES "tasks"(id),
  created_at INTEGER NOT NULL,
  PRIMARY KEY (task_id, depends_on_task_id),
  CHECK (task_id <> depends_on_task_id)
) STRICT;
CREATE INDEX task_dependencies_upstream ON task_dependencies(depends_on_task_id, task_id);

-- +goose Up
-- The task.changed Hook of each plugin. hook_cursor is the last task_entries.id that the Hook got
-- or skipped. It is NULL until the Hook starts at its first enable. hook_failures counts the failed
-- calls for the next entry. An installed plugin has no Hook yet, so its cursor is NULL.
ALTER TABLE plugins ADD COLUMN hook_cursor INTEGER;
ALTER TABLE plugins ADD COLUMN hook_failures INTEGER NOT NULL DEFAULT 0;
ALTER TABLE plugins ADD COLUMN hook_error TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE plugins DROP COLUMN hook_error;
ALTER TABLE plugins DROP COLUMN hook_failures;
ALTER TABLE plugins DROP COLUMN hook_cursor;

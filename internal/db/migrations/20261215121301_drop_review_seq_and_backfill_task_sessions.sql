-- +goose Up
INSERT OR IGNORE INTO task_sessions (task_id, session_id, linked_at)
SELECT id, responsible_session_id, coalesce(nullif(last_milestone_at, 0), updated_at)
FROM tasks
WHERE responsible_session_id IS NOT NULL;

ALTER TABLE tasks DROP COLUMN review_seq;

-- +goose Down
ALTER TABLE tasks ADD COLUMN review_seq INTEGER NOT NULL DEFAULT 0;

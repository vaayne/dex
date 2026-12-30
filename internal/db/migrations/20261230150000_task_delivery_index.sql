-- +goose Up
CREATE INDEX submissions_task_delivery
ON submissions (id, session_id, created_at)
WHERE source = 'task';

-- +goose Down
DROP INDEX submissions_task_delivery;

-- +goose Up
UPDATE tasks
SET status = 'ready',
    responsible_session_id = NULL,
    next_check_at = NULL,
    attention_reason = '',
    acceptance_result = '',
    review_seq = 0,
    generation = generation + 1
WHERE stopped = 1 AND status IN ('in_progress', 'in_review');

UPDATE tasks SET status = 'ready' WHERE status = 'backlog';

ALTER TABLE tasks DROP COLUMN stopped;

-- +goose Down
ALTER TABLE tasks ADD COLUMN stopped INTEGER NOT NULL DEFAULT 0 CHECK (stopped IN (0, 1));

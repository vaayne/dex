-- +goose Up
-- A Task question stays in its own delivery Session, so Main no longer queues one.
-- Dismiss saved queued questions before the one-open index covers them.
UPDATE questions
SET status = 'dismissed', settled_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE queued = 1 AND status IN ('open', 'answered');
DROP INDEX questions_one_open;
ALTER TABLE questions DROP COLUMN queued;
CREATE UNIQUE INDEX questions_one_open ON questions (session_id) WHERE status = 'open';

-- +goose Down
DROP INDEX questions_one_open;
ALTER TABLE questions ADD COLUMN queued INTEGER NOT NULL DEFAULT 0 CHECK (queued IN (0, 1));
CREATE UNIQUE INDEX questions_one_open ON questions (session_id) WHERE status = 'open' AND queued = 0;

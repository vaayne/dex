-- +goose Up
-- A backward scan also returns the highest rowid when settlement times tie.
CREATE INDEX submissions_session_settled ON submissions (session_id, settled_at)
WHERE status <> 'pending';

-- +goose Down
DROP INDEX submissions_session_settled;

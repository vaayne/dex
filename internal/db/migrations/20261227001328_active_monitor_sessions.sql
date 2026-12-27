-- +goose Up
-- Board groups live Monitors by Session on each refresh.
CREATE INDEX monitors_active_session ON monitors (session_id)
WHERE state IN ('scheduled', 'starting', 'running');

-- +goose Down
DROP INDEX monitors_active_session;

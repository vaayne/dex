-- +goose Up
ALTER TABLE sessions ADD COLUMN acp_mode TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE sessions DROP COLUMN acp_mode;

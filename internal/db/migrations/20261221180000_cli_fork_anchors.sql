-- +goose Up
ALTER TABLE cli_attempts ADD COLUMN fork_anchor TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE cli_attempts DROP COLUMN fork_anchor;

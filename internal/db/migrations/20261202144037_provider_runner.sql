-- +goose Up
ALTER TABLE providers ADD COLUMN runner_id TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE providers DROP COLUMN runner_id;

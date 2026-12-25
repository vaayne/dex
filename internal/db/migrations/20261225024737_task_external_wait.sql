-- +goose Up
ALTER TABLE tasks ADD COLUMN external_wait TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE tasks DROP COLUMN external_wait;

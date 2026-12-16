-- +goose Up
ALTER TABLE providers ADD COLUMN model_configs TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE providers DROP COLUMN model_configs;

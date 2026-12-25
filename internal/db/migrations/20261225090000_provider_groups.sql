-- +goose Up
ALTER TABLE system_settings ADD COLUMN provider_groups TEXT NOT NULL DEFAULT '[]';
ALTER TABLE cli_attempts ADD COLUMN provider_id TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE cli_attempts DROP COLUMN provider_id;
ALTER TABLE system_settings DROP COLUMN provider_groups;

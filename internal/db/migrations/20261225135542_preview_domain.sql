-- +goose Up
ALTER TABLE system_settings ADD COLUMN preview_domain TEXT NOT NULL DEFAULT '';
ALTER TABLE system_settings ADD COLUMN preview_console TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE system_settings DROP COLUMN preview_console;
ALTER TABLE system_settings DROP COLUMN preview_domain;

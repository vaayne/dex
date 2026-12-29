-- +goose Up
ALTER TABLE system_settings DROP COLUMN preview_domain;
ALTER TABLE system_settings DROP COLUMN preview_console;

-- +goose Down
-- Restore the columns for older binaries. Use a pre-upgrade backup to recover saved values.
ALTER TABLE system_settings ADD COLUMN preview_domain TEXT NOT NULL DEFAULT '';
ALTER TABLE system_settings ADD COLUMN preview_console TEXT NOT NULL DEFAULT '';

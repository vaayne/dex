-- +goose Up
-- The poll cursor is plugin JSON. NULL means the plugin starts from its own default.
ALTER TABLE plugin_sources ADD COLUMN poll_cursor TEXT CHECK (poll_cursor IS NULL OR json_valid(poll_cursor));
ALTER TABLE plugin_sources ADD COLUMN polled_at INTEGER;

-- +goose Down
ALTER TABLE plugin_sources DROP COLUMN polled_at;
ALTER TABLE plugin_sources DROP COLUMN poll_cursor;

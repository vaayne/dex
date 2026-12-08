-- +goose Up
ALTER TABLE sessions DROP COLUMN acp_mode;
ALTER TABLE acp_bindings DROP COLUMN protocol_version;
ALTER TABLE acp_bindings DROP COLUMN commands_json;

-- +goose Down
ALTER TABLE acp_bindings ADD COLUMN commands_json TEXT NOT NULL DEFAULT '';
ALTER TABLE acp_bindings ADD COLUMN protocol_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN acp_mode TEXT NOT NULL DEFAULT '';

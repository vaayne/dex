-- +goose Up
ALTER TABLE acp_bindings DROP COLUMN protocol_version;
ALTER TABLE acp_bindings DROP COLUMN commands_json;

-- +goose Down
ALTER TABLE acp_bindings ADD COLUMN commands_json TEXT NOT NULL DEFAULT '';
ALTER TABLE acp_bindings ADD COLUMN protocol_version INTEGER NOT NULL DEFAULT 0;

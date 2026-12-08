-- +goose Up
ALTER TABLE acp_bindings ADD COLUMN protocol_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE acp_bindings ADD COLUMN usage_json TEXT NOT NULL DEFAULT '';
ALTER TABLE acp_bindings ADD COLUMN commands_json TEXT NOT NULL DEFAULT '';
ALTER TABLE acp_bindings ADD COLUMN instructions_hash TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE acp_bindings DROP COLUMN instructions_hash;
ALTER TABLE acp_bindings DROP COLUMN commands_json;
ALTER TABLE acp_bindings DROP COLUMN usage_json;
ALTER TABLE acp_bindings DROP COLUMN protocol_version;

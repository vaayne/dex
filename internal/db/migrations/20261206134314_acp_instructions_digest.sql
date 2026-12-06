-- +goose Up
ALTER TABLE acp_bindings ADD COLUMN instructions_digest TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE acp_bindings DROP COLUMN instructions_digest;

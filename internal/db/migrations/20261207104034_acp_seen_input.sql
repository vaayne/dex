-- +goose Up
ALTER TABLE acp_bindings ADD COLUMN seen_input INTEGER NOT NULL DEFAULT 0;
ALTER TABLE acp_bindings DROP COLUMN seen_task;
ALTER TABLE acp_bindings DROP COLUMN needs_context;

-- +goose Down
ALTER TABLE acp_bindings ADD COLUMN seen_task INTEGER NOT NULL DEFAULT 0;
ALTER TABLE acp_bindings ADD COLUMN needs_context INTEGER NOT NULL DEFAULT 1;
ALTER TABLE acp_bindings DROP COLUMN seen_input;

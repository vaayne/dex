-- +goose Up
ALTER TABLE acp_bindings ADD COLUMN runner_id TEXT NOT NULL DEFAULT 'local';
ALTER TABLE acp_bindings ADD COLUMN cwd TEXT NOT NULL DEFAULT '';
ALTER TABLE acp_bindings ADD COLUMN seen_task INTEGER NOT NULL DEFAULT 0;
ALTER TABLE acp_bindings ADD COLUMN needs_context INTEGER NOT NULL DEFAULT 1;

-- Keep the original process location so replacement can check for a live process.
UPDATE acp_bindings SET
    runner_id = COALESCE(NULLIF((SELECT runner_id FROM sessions WHERE id = session_id), ''), 'local'),
    cwd = (SELECT cwd FROM sessions WHERE id = session_id);

-- +goose Down
ALTER TABLE acp_bindings DROP COLUMN needs_context;
ALTER TABLE acp_bindings DROP COLUMN seen_task;
ALTER TABLE acp_bindings DROP COLUMN cwd;
ALTER TABLE acp_bindings DROP COLUMN runner_id;

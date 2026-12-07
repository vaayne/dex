-- +goose Up
ALTER TABLE providers ADD COLUMN args TEXT NOT NULL DEFAULT '';
ALTER TABLE providers ADD COLUMN auto_approve INTEGER NOT NULL DEFAULT 0 CHECK (auto_approve IN (0, 1));

-- Keep the old argument for commands whose default arguments changed.
UPDATE providers
SET args = 'acp'
WHERE api = 'acp'
    AND (
        command GLOB '*-acp'
        OR ('/' || command) GLOB '*/copilot'
        OR ('/' || command) GLOB '*/qwen'
        OR ('/' || command) GLOB '*/auggie'
        OR ('/' || command) GLOB '*/cline'
        OR ('/' || command) GLOB '*/droid'
    )
    AND ('/' || command) NOT GLOB '*/claude-agent-acp'
    AND ('/' || command) NOT GLOB '*/claude-code-acp'
    AND ('/' || command) NOT GLOB '*/codex-acp';

-- +goose Down
ALTER TABLE providers DROP COLUMN auto_approve;
ALTER TABLE providers DROP COLUMN args;

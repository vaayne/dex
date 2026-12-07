-- +goose Up
ALTER TABLE providers ADD COLUMN args TEXT NOT NULL DEFAULT '';
ALTER TABLE providers ADD COLUMN auto_approve INTEGER NOT NULL DEFAULT 0 CHECK (auto_approve IN (0, 1));

-- Save the arguments that this command used before the upgrade.
UPDATE providers
SET args = CASE
    WHEN ('/' || command) GLOB '*/agy' THEN 'acp --disable-telemetry --cli_log_file /dev/null'
    WHEN ('/' || command) GLOB '*/claude-agent-acp'
        OR ('/' || command) GLOB '*/claude-code-acp'
        OR ('/' || command) GLOB '*/codex-acp' THEN ''
    WHEN ('/' || command) GLOB '*/gemini' THEN '--acp'
    ELSE 'acp'
END
WHERE api = 'acp';

-- +goose Down
ALTER TABLE providers DROP COLUMN auto_approve;
ALTER TABLE providers DROP COLUMN args;

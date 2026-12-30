-- +goose Up
-- A saved Runner already owns its path, including an empty workspace path.
UPDATE sessions AS s
SET runner_id = coalesce(nullif(b.runner_id, ''), 'local'),
    cwd = coalesce(nullif(s.cwd, ''), b.cwd)
FROM bots AS b
WHERE s.bot_id = b.id AND s.runner_id = '' AND s.project_id IS NULL
    AND (b.runner_id <> '' OR b.cwd <> '' OR s.cwd <> '');

UPDATE automations AS a
SET runner_id = coalesce(nullif(b.runner_id, ''), 'local'),
    cwd = coalesce(nullif(a.cwd, ''), b.cwd)
FROM bots AS b
WHERE a.bot_id = b.id AND a.runner_id = '' AND a.target_session_id IS NULL
    AND (b.runner_id <> '' OR b.cwd <> '' OR a.cwd <> '');

ALTER TABLE bots DROP COLUMN cwd;
ALTER TABLE bots DROP COLUMN runner_id;

-- +goose Down
ALTER TABLE bots ADD COLUMN runner_id TEXT NOT NULL DEFAULT '';
ALTER TABLE bots ADD COLUMN cwd TEXT NOT NULL DEFAULT '';

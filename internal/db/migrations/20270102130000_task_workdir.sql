-- +goose Up
ALTER TABLE tasks ADD COLUMN runner_id TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN cwd TEXT NOT NULL DEFAULT '' CHECK (cwd = '' OR runner_id <> '');
ALTER TABLE sessions ADD COLUMN workdir_explicit INTEGER NOT NULL DEFAULT 0 CHECK (workdir_explicit IN (0, 1));

-- Backfill active legacy Tasks from their responsible Session's effective environment.
-- Empty runner_id on a non-project Session resolves to local while keeping its saved cwd;
-- empty runner_id on a Project Session inherits the Project workdir while keeping any saved cwd.
UPDATE tasks
SET
    runner_id = CASE
        WHEN (SELECT s.runner_id FROM sessions s WHERE s.id = tasks.responsible_session_id) <> ''
            THEN (SELECT s.runner_id FROM sessions s WHERE s.id = tasks.responsible_session_id)
        WHEN tasks.project_id IS NOT NULL
            THEN coalesce((SELECT json_extract(p.workdir, '$.runnerId') FROM projects p WHERE p.id = tasks.project_id), 'local')
        ELSE 'local'
    END,
    cwd = CASE
        WHEN (SELECT s.runner_id FROM sessions s WHERE s.id = tasks.responsible_session_id) <> ''
            THEN (SELECT s.cwd FROM sessions s WHERE s.id = tasks.responsible_session_id)
        WHEN tasks.project_id IS NOT NULL
            THEN coalesce(
                nullif((SELECT s.cwd FROM sessions s WHERE s.id = tasks.responsible_session_id), ''),
                (SELECT json_extract(p.workdir, '$.path') FROM projects p WHERE p.id = tasks.project_id),
                ''
            )
        ELSE (SELECT s.cwd FROM sessions s WHERE s.id = tasks.responsible_session_id)
    END
WHERE tasks.responsible_session_id IS NOT NULL
  AND EXISTS (SELECT 1 FROM sessions s WHERE s.id = tasks.responsible_session_id);

-- +goose Down
ALTER TABLE sessions DROP COLUMN workdir_explicit;
ALTER TABLE tasks DROP COLUMN cwd;
ALTER TABLE tasks DROP COLUMN runner_id;

-- name: GetProject :one
SELECT * FROM projects WHERE id = ?;

-- name: ListProjects :many
SELECT * FROM projects ORDER BY created_at, id;

-- name: HasProjects :one
SELECT EXISTS(SELECT 1 FROM projects);

-- name: ValidProjectMain :one
SELECT EXISTS(SELECT 1 FROM main_sessions WHERE id = @session_id AND project_id = @project_id);

-- name: CreateProjectMain :one
INSERT INTO sessions (id, bot_id, channel_key, project_id, created_at)
VALUES ((SELECT last_id + 1 FROM session_id_watermark WHERE id = 1),
        'coordinator', 'project:' || @project_id, @project_id, @created_at)
RETURNING id;

-- name: CreateProject :one
INSERT INTO projects (id, name, icon, description, instructions, workdir, main_session_id, creation_hash, created_at, updated_at)
VALUES (@id, @name, @icon, @description, @instructions, @workdir, @main_session_id, @creation_hash, @now, @now)
RETURNING *;

-- name: UpdateProject :one
UPDATE projects SET name = @name, icon = @icon, description = @description,
    instructions = @instructions, workdir = @workdir, updated_at = @updated_at
WHERE projects.id = @id AND (workdir IS @workdir OR NOT EXISTS (
    SELECT 1 FROM sessions s
    WHERE s.project_id = projects.id AND s.runner_id = '' AND s.cwd = ''
      AND (EXISTS (SELECT 1 FROM submissions u WHERE u.session_id = s.id AND u.status = 'pending')
        OR (s.execution_id IS NOT NULL AND
            coalesce(json_extract(projects.workdir, '$.runnerId'), 'local') <>
            coalesce(json_extract(@workdir, '$.runnerId'), 'local')))
)) RETURNING *;

-- name: PinProjectLocations :execrows
-- Freeze the old default before admission or a Project edit, including legacy executions.
UPDATE sessions SET
    runner_id = coalesce(json_extract(p.workdir, '$.runnerId'), 'local'),
    cwd = coalesce(nullif(sessions.cwd, ''), json_extract(p.workdir, '$.path'), '')
FROM projects p
WHERE sessions.project_id = p.id AND p.id = @project AND sessions.runner_id = ''
  AND (sessions.id = @session OR (@session = 0 AND
    (sessions.execution_id IS NOT NULL OR EXISTS (
      SELECT 1 FROM submissions u WHERE u.session_id = sessions.id AND u.status = 'pending'
    ))));

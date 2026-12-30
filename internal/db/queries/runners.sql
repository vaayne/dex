-- name: ListRunners :many
SELECT * FROM runners ORDER BY created_at, id;

-- name: GetRunner :one
SELECT * FROM runners WHERE id = ?;

-- name: CreateRunner :one
INSERT INTO runners (id, name, kind, config, secret, created_at, updated_at, description)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: UpdateRunner :one
UPDATE runners
SET name = @name, kind = @kind, config = @config, secret = @secret, updated_at = @updated_at,
    description = coalesce(sqlc.narg(description), description)
WHERE id = @id
RETURNING *;

-- name: DeleteRunnerIfUnused :execrows
DELETE FROM runners
WHERE runners.id = @id
  AND NOT EXISTS (
      SELECT 1 FROM projects WHERE json_extract(workdir, '$.runnerId') = runners.id
  )
  AND NOT EXISTS (
      SELECT 1 FROM providers WHERE providers.runner_id = runners.id AND providers.api = 'oar'
  );

-- name: RunnerHasCLIProviders :one
SELECT EXISTS(SELECT 1 FROM providers WHERE runner_id = ? AND api = 'oar');

-- name: ListActiveBotsByRunner :many
SELECT DISTINCT b.id, b.name FROM bots b JOIN sessions s ON s.bot_id = b.id
LEFT JOIN projects p ON p.id = s.project_id
WHERE coalesce(nullif(s.runner_id, ''), json_extract(p.workdir, '$.runnerId')) = @runner_id
ORDER BY b.created_at, b.id;

-- name: SetSessionRunner :execrows
-- Select a Session's Runner before its first message.
UPDATE sessions SET runner_id = @runner_id, cwd = ''
WHERE sessions.id = @id AND sessions.bot_id = @bot_id AND sessions.execution_id IS NULL AND sessions.forked_from IS NULL
  AND NOT EXISTS (SELECT 1 FROM submissions s WHERE s.session_id = sessions.id);

-- name: ListBotExecutions :many
-- The native conversations of a Bot's Sessions, with their explicit Runner selection.
SELECT execution_id, runner_id FROM sessions
WHERE bot_id = @bot_id AND execution_id IS NOT NULL;

-- name: LastAutomationRunLocation :one
-- The Runner and working directory of the newest run in an Automation Session.
SELECT r.runner_id, r.cwd FROM automation_runs r
JOIN submissions s ON s.id = r.id
WHERE s.session_id = ?
ORDER BY s.created_at DESC, s.id DESC
LIMIT 1;

-- name: TailcatIdentity :one
SELECT identity FROM tailcat_server WHERE id = 1;

-- name: SaveTailcatIdentity :exec
INSERT INTO tailcat_server (id, identity) VALUES (1, ?);

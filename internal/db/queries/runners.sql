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
      SELECT 1 FROM bots WHERE bots.runner_id = runners.id AND bots.archived_at IS NULL
  );

-- name: ListActiveBotsByRunner :many
SELECT id, name FROM bots
WHERE runner_id = ? AND archived_at IS NULL
ORDER BY created_at, id;

-- name: GetBotBinding :one
-- found_id is empty when runner_id names a deleted Runner.
SELECT
    a.runner_id,
    a.runner_sandbox_id,
    CAST(coalesce(e.id, '') AS TEXT) AS found_id,
    CAST(coalesce(e.kind, '') AS TEXT) AS kind,
    CAST(coalesce(e.config, '') AS TEXT) AS config,
    CAST(coalesce(e.secret, '') AS TEXT) AS secret,
    CAST(coalesce(e.updated_at, 0) AS INTEGER) AS updated_at
FROM bots a
LEFT JOIN runners e ON e.id = a.runner_id
WHERE a.id = ?;

-- name: SetBotRunnerSandboxID :exec
UPDATE bots
SET runner_sandbox_id = @sandbox_id
WHERE id = @bot_id AND runner_id = @runner_id;

-- name: ClearBotRunnerSandboxID :exec
UPDATE bots
SET runner_sandbox_id = ''
WHERE id = @bot_id AND runner_sandbox_id = @sandbox_id;

-- name: SetSessionRunner :execrows
-- Select a Session's Runner before its first message.
UPDATE sessions SET runner_id = @runner_id, cwd = ''
WHERE sessions.id = @id AND sessions.bot_id = @bot_id AND sessions.execution_id IS NULL AND sessions.forked_from IS NULL
  AND NOT EXISTS (SELECT 1 FROM submissions s WHERE s.session_id = sessions.id);

-- name: CountDefaultSessionWork :one
-- A change to the Bot's Runner waits for unsettled input, running Processes, and native
-- cancellation in Sessions that follow it. This includes input that PiG accepted but has not
-- run. Session Stop settles the receipts before native execution stops, so abort_pending
-- keeps the Session counted until the native stop ends. Keep the predicates equal to the
-- ListDefaultSession* queries.
SELECT
    (SELECT count(*) FROM submissions s JOIN sessions c ON c.id = s.session_id
     WHERE c.bot_id = @bot_id AND c.runner_id = '' AND s.status = 'pending')
    + (SELECT count(*) FROM background_commands b JOIN sessions c ON c.id = b.session_id
       WHERE c.bot_id = @bot_id AND c.runner_id = '' AND b.state IN ('starting', 'running'))
    + (SELECT count(*) FROM sessions c
       WHERE c.bot_id = @bot_id AND c.runner_id = '' AND c.abort_pending = 1);

-- name: ListDefaultSessionInputs :many
-- The pending input that CountDefaultSessionWork counts, in receipt order.
SELECT s.id, s.session_id FROM submissions s JOIN sessions c ON c.id = s.session_id
WHERE c.bot_id = @bot_id AND c.runner_id = '' AND s.status = 'pending'
ORDER BY s.rowid
LIMIT @row_limit;

-- name: ListDefaultSessionProcesses :many
-- The Sessions of the Processes that CountDefaultSessionWork counts, one row for each Process.
SELECT b.id, b.session_id FROM background_commands b JOIN sessions c ON c.id = b.session_id
WHERE c.bot_id = @bot_id AND c.runner_id = '' AND b.state IN ('starting', 'running')
ORDER BY b.process_started_at, b.id
LIMIT @row_limit;

-- name: ListDefaultSessionStops :many
-- The Sessions whose native cancellation CountDefaultSessionWork counts.
SELECT c.id FROM sessions c
WHERE c.bot_id = @bot_id AND c.runner_id = '' AND c.abort_pending = 1
ORDER BY c.id
LIMIT @row_limit;

-- name: ClearDefaultSessionCwd :exec
-- Sessions that follow the Bot's Runner start in the new Runner's workspace.
UPDATE sessions SET cwd = '' WHERE bot_id = ? AND runner_id = '';

-- name: ClearDefaultAutomationCwd :exec
-- Automations that follow the Bot's Runner use the new Runner's workspace.
UPDATE automations SET cwd = '' WHERE bot_id = ? AND runner_id = '';

-- name: RetireAutomationSession :exec
-- An Automation Session on another Runner stays readable but can no longer be reused.
UPDATE sessions SET channel_key = @channel_key WHERE id = @id;

-- name: CountPendingBot :one
SELECT count(*)
FROM submissions s JOIN sessions c ON c.id = s.session_id
WHERE c.bot_id = ? AND s.status = 'pending';

-- name: LastAutomationRunLocation :one
-- The Runner and project of the newest run in an Automation Session.
SELECT r.runner_id, r.cwd FROM automation_runs r
JOIN submissions s ON s.id = r.id
WHERE s.session_id = ?
ORDER BY s.created_at DESC, s.id DESC
LIMIT 1;

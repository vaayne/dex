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
  )
  AND NOT EXISTS (
      SELECT 1 FROM providers WHERE providers.runner_id = runners.id AND providers.api = 'acp'
  );

-- name: RunnerHasAcpProviders :one
SELECT EXISTS(SELECT 1 FROM providers WHERE runner_id = ? AND api = 'acp');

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

-- name: SessionMoveBlocker :one
SELECT CASE
    WHEN EXISTS (SELECT 1 FROM background_commands b WHERE b.session_id = @session_id AND b.state = 'unknown')
        THEN 'unknown'
    WHEN c.abort_pending = 1
        OR EXISTS (SELECT 1 FROM main_turn_stops m WHERE m.session_id = @session_id)
        OR EXISTS (SELECT 1 FROM submissions s WHERE s.session_id = @session_id AND s.status = 'pending')
        OR EXISTS (SELECT 1 FROM background_commands b WHERE b.session_id = @session_id AND b.state IN ('starting', 'running'))
        THEN 'busy'
    ELSE ''
END AS blocker
FROM sessions c WHERE c.id = @session_id;

-- name: CountDefaultSessionWork :one
-- A change to the Bot's Runner waits for unsettled input, running Processes, and Stops in
-- Sessions that follow it. This includes input that PiG accepted but has not run. Session Stop
-- settles its receipts before the native stop ends, and a Main task Stop can resume the Inbox,
-- so abort_pending and main_turn_stops count until reconciliation ends them. Only pending
-- input can move with the change; see ListDefaultSessionPending.
SELECT
    (SELECT count(*) FROM submissions s JOIN sessions c ON c.id = s.session_id
     WHERE c.bot_id = @bot_id AND c.runner_id = '' AND s.status = 'pending')
    + (SELECT count(*) FROM background_commands b JOIN sessions c ON c.id = b.session_id
       WHERE c.bot_id = @bot_id AND c.runner_id = '' AND b.state IN ('starting', 'running'))
    + (SELECT count(*) FROM sessions c
       WHERE c.bot_id = @bot_id AND c.runner_id = '' AND c.abort_pending = 1)
    + (SELECT count(*) FROM main_turn_stops m JOIN sessions c ON c.id = m.session_id
       WHERE c.bot_id = @bot_id AND c.runner_id = '');

-- name: ListDefaultSessionPending :many
-- The pending input of the Sessions that follow the Bot's Runner, in receipt order.
SELECT s.id, s.session_id, s.kind, s.producer, s.attachments, s.admitted_at, s.stop_requested,
    s.parent_request_id, c.execution_id
FROM submissions s JOIN sessions c ON c.id = s.session_id
WHERE c.bot_id = @bot_id AND c.runner_id = '' AND s.status = 'pending'
ORDER BY s.rowid;

-- name: CountDefaultSessionUnknownProcesses :one
-- Processes that a crash left without a known end can still run on the earlier Runner.
SELECT count(*) FROM background_commands b JOIN sessions c ON c.id = b.session_id
WHERE c.bot_id = @bot_id AND c.runner_id = '' AND b.state = 'unknown';

-- name: ListBotExecutions :many
-- The native conversations of a Bot's Sessions, with their explicit Runner selection.
SELECT execution_id, runner_id FROM sessions
WHERE bot_id = @bot_id AND execution_id IS NOT NULL;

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

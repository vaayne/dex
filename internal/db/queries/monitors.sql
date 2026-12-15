-- name: CreateMonitor :execrows
-- A timer Monitor. state is scheduled: the dispatcher claims it when due.
INSERT INTO monitors (
    id, operation_key, bot_id, session_id, root_request_id, source_submission_id,
    chain_depth, due_at, time_zone, prompt, state, created_at, updated_at,
    command, check_env, check_vault, event_filter, interval_seconds, max_runs, expires_at,
    target_execution_id, target_runner_id, target_runner_revision, target_cwd, kind
) VALUES (
    @id, @operation_key, @bot_id, @session_id, @root_request_id, @source_submission_id,
    @chain_depth, @due_at, @time_zone, @prompt, 'scheduled', @created_at, @updated_at,
    @command, @check_env, @check_vault, @event_filter, @interval_seconds, @max_runs, @expires_at,
    @target_execution_id, @target_runner_id, @target_runner_revision, @target_cwd,
    CASE WHEN @event_filter <> '' THEN 'event' ELSE 'timer' END
)
ON CONFLICT (operation_key) DO NOTHING;

-- name: CreateCommand :execrows
-- A command Monitor. The row exists before the process, in state starting, so a crash between the
-- two leaves a row that Recover settles, and a replay of the same call finds it and never starts a
-- second process.
INSERT INTO monitors (
    id, operation_key, bot_id, session_id, root_request_id, source_submission_id,
    chain_depth, due_at, time_zone, prompt, state, created_at, updated_at,
    max_runs, kind, label, command, cwd, output_path, timeout_ms, wake
) VALUES (
    @id, @operation_key, @bot_id, @session_id, @root_request_id, @source_submission_id,
    @chain_depth, 0, 'UTC', '', 'starting', @created_at, @created_at,
    1, 'command', @label, @command, @cwd, @output_path, @timeout_ms, @wake
)
ON CONFLICT (operation_key) DO NOTHING;

-- name: GetMonitor :one
SELECT * FROM monitors WHERE id = ?;

-- name: GetMonitorByOperationKey :one
SELECT * FROM monitors WHERE operation_key = ?;

-- name: ListDueMonitors :many
SELECT * FROM monitors
WHERE state = 'scheduled' AND (running = 1 OR due_at <= @now OR (expires_at > 0 AND expires_at <= @now))
ORDER BY due_at ASC, rowid ASC;

-- name: ClaimMonitor :execrows
UPDATE monitors SET running = 1, runs = runs + 1, updated_at = @now
WHERE id = @id AND state = 'scheduled' AND running = 0 AND runs < max_runs;

-- name: FinishMonitor :execrows
UPDATE monitors
SET state = @state, fire_submission_id = coalesce(sqlc.narg(fire_submission_id), fire_submission_id),
    due_at = @due_at, runs = @new_runs, output_hash = @output_hash, outcome = @outcome, running = 0,
    updated_at = @updated_at, ended_at = sqlc.narg(ended_at)
WHERE id = @id AND state = 'scheduled' AND runs = @runs;

-- name: CancelMonitor :execrows
UPDATE monitors
SET state = 'cancelled', outcome = CASE WHEN running = 1 THEN 'stop requested; check termination unconfirmed' ELSE 'cancelled' END,
    running = 0, updated_at = @updated_at, ended_at = @updated_at
WHERE id = @id AND session_id = @session_id AND state = 'scheduled';

-- name: CancelMonitorsBySession :execrows
UPDATE monitors
SET state = 'cancelled', outcome = CASE WHEN running = 1 THEN 'stop requested; check termination unconfirmed' ELSE 'session stopped or cleared' END,
    running = 0, updated_at = @updated_at, ended_at = @updated_at
WHERE session_id = @session_id AND state = 'scheduled';

-- name: MarkCommandRunning :execrows
UPDATE monitors SET state = 'running', pid = @pid, pgid = @pgid, process_started_at = @started_at
WHERE id = @id AND kind = 'command' AND state = 'starting';

-- name: DeleteCommandStart :exec
-- A command that never started leaves no row, so a replayed call can try again.
DELETE FROM monitors WHERE id = ? AND kind = 'command' AND state = 'starting';

-- name: FinishCommand :execrows
UPDATE monitors
SET state = @state, exit_status = @exit_status, reason = @reason, ended_at = @ended_at, updated_at = @ended_at,
    runs = 1
WHERE id = @id AND kind = 'command' AND state IN ('starting', 'running');

-- name: MarkCommandsUnknown :execrows
-- dex stops its commands when it shuts down, so a stored start or run after a restart is a crash:
-- the process may still run, and dex does not say that it ended.
UPDATE monitors SET state = 'unknown' WHERE kind = 'command' AND state IN ('starting', 'running');

-- name: CountActiveMonitors :one
-- Every row that holds a slot of the Session: a timer that waits for its turn, a command that runs,
-- and a command that has not started yet.
SELECT count(*) FROM monitors WHERE session_id = ? AND state IN ('scheduled', 'starting', 'running');

-- name: ListActiveMonitorSessions :many
SELECT session_id, CAST(count(*) AS INTEGER) AS active_count
FROM monitors
WHERE state IN ('scheduled', 'starting', 'running')
GROUP BY session_id;

-- name: ListActiveCommandIDs :many
SELECT id FROM monitors WHERE session_id = ? AND kind = 'command' AND state IN ('starting', 'running');

-- name: ListActiveCommandIDsByBot :many
SELECT id FROM monitors WHERE bot_id = ? AND kind = 'command' AND state IN ('starting', 'running');

-- name: CountActiveCommands :one
SELECT count(*) FROM monitors WHERE bot_id = ? AND kind = 'command' AND state IN ('starting', 'running');

-- name: ListMonitorsBySession :many
-- Keep every active Monitor and at most three records in each group of ended ones.
WITH scoped AS (
    SELECT id, state, due_at, created_at, coalesce(ended_at, created_at) AS ended_sort
    FROM monitors WHERE monitors.session_id = ?
), active AS (
    SELECT id FROM scoped WHERE state IN ('scheduled', 'starting', 'running')
), recent AS (
    SELECT id FROM scoped WHERE state IN ('fired', 'cancelled', 'expired', 'exited', 'stopped', 'timed_out')
    ORDER BY ended_sort DESC, id DESC LIMIT 3
), unknown AS (
    SELECT id FROM scoped WHERE state = 'unknown'
    ORDER BY ended_sort DESC, id DESC LIMIT 3
)
SELECT * FROM monitors WHERE id IN (
    SELECT id FROM active UNION ALL SELECT id FROM recent UNION ALL SELECT id FROM unknown
)
ORDER BY CASE WHEN state IN ('scheduled', 'starting', 'running') THEN 0 ELSE 1 END,
    CASE WHEN state = 'scheduled' THEN due_at END ASC,
    coalesce(ended_at, created_at) DESC, rowid DESC;

-- name: MatchSourceMonitors :exec
-- Run in the same writer transaction as either registration or trusted intake.
-- A match moves the existing schedule forward. Only the dispatcher can wake it.
UPDATE monitors SET due_at = CAST(@now AS INTEGER)
WHERE state = 'scheduled' AND event_filter <> '' AND bot_id = @bot_id
AND due_at = expires_at AND expires_at > CAST(@now AS INTEGER)
AND EXISTS (
    SELECT 1 FROM events e
    WHERE e.trusted_bot_id = monitors.bot_id AND e.trusted_bot_id IS NOT NULL
    AND e.namespace = (monitors.event_filter ->> 'namespace')
    AND e.event_type = (monitors.event_filter ->> 'eventType')
    AND e.revision = (monitors.event_filter ->> 'revision')
    AND e.occurred_at > 0 AND max(e.occurred_at, e.received_at) <= monitors.expires_at
    AND EXISTS (SELECT 1 FROM json_each(e.objects) o
        WHERE (o.value ->> 'type') = (monitors.event_filter ->> 'objectType')
          AND (o.value ->> 'key') = (monitors.event_filter ->> 'objectKey'))
);

-- name: ListPendingMonitorEvents :many
SELECT s.id FROM monitors m JOIN submissions s ON s.session_id = m.session_id
WHERE m.id = ? AND s.source = 'wake' AND s.source_key = s.id
  AND (s.status = 'pending' OR (s.status = 'unanswered' AND s.reason = 'aborted'))
  AND (s.id = m.fire_submission_id OR substr(s.id, 1, length(m.id) + 9) = 'monitor:' || m.id || ':')
ORDER BY s.rowid;

-- name: ConsumeCommandWake :execrows
-- Removes an un-admitted pending command wake when a waiter observes the terminal state in-turn,
-- preventing a redundant post-turn wake.
DELETE FROM submissions
WHERE id = @id AND session_id = @session_id AND status = 'pending' AND admitted_at IS NULL;

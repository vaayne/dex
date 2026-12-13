-- name: CreateMonitor :execrows
INSERT INTO monitors (
    id, operation_key, bot_id, session_id, root_request_id, source_submission_id,
    chain_depth, due_at, time_zone, prompt, state, created_at, updated_at,
    check_command, check_env, check_vault, interval_seconds, max_runs, expires_at,
    target_execution_id, target_runner_id, target_runner_revision, target_cwd, event_filter
) VALUES (
    @id, @operation_key, @bot_id, @session_id, @root_request_id, @source_submission_id,
    @chain_depth, @due_at, @time_zone, @prompt, 'scheduled', @created_at, @updated_at,
    @check_command, @check_env, @check_vault, @interval_seconds, @max_runs, @expires_at,
    @target_execution_id, @target_runner_id, @target_runner_revision, @target_cwd, @event_filter
)
ON CONFLICT (operation_key) DO NOTHING;

-- name: GetMonitor :one
SELECT * FROM monitors WHERE id = ?;

-- name: GetMonitorByOperationKey :one
SELECT * FROM monitors WHERE operation_key = ?;

-- name: CountScheduledMonitors :one
SELECT count(*) FROM monitors WHERE session_id = ? AND state = 'scheduled';

-- name: ListMonitorsBySession :many
SELECT * FROM monitors
WHERE session_id = ?
ORDER BY CASE WHEN state = 'scheduled' THEN 0 ELSE 1 END,
    CASE WHEN state = 'scheduled' THEN due_at END ASC, updated_at DESC, rowid DESC
LIMIT 50;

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
    due_at = @due_at, runs = @new_runs, output_hash = @output_hash, outcome = @outcome, running = 0, updated_at = @updated_at
WHERE id = @id AND state = 'scheduled' AND runs = @runs;

-- name: CancelMonitor :execrows
UPDATE monitors
SET state = 'cancelled', outcome = CASE WHEN running = 1 THEN 'stop requested; check termination unconfirmed' ELSE 'cancelled' END,
    running = 0, updated_at = @updated_at
WHERE id = @id AND session_id = @session_id AND state = 'scheduled';

-- name: CancelMonitorsBySession :execrows
UPDATE monitors
SET state = 'cancelled', outcome = CASE WHEN running = 1 THEN 'stop requested; check termination unconfirmed' ELSE 'session stopped or cleared' END,
    running = 0, updated_at = @updated_at
WHERE session_id = @session_id AND state = 'scheduled';

-- name: CreateMonitorSubmission :execrows
INSERT INTO submissions (id, session_id, content, attachments, source_key, origin, producer, reply_channel, reply_peer, kind, status, created_at, channel_context, when_busy)
SELECT @id, t.session_id, @content, 'null', @id, root.origin, 'scheduler', '', '', 'wake', 'pending', @created_at, root.channel_context, 'followUp'
FROM monitors t JOIN submissions root ON root.id = t.root_request_id
WHERE t.id = @monitor_id
ON CONFLICT DO NOTHING;

-- name: ListPendingMonitorEvents :many
SELECT s.id FROM monitors m JOIN submissions s ON s.session_id = m.session_id
WHERE m.id = ? AND s.kind = 'wake' AND s.source_key = s.id
  AND (s.status = 'pending' OR (s.status = 'unanswered' AND s.reason = 'aborted'))
  AND (s.id = m.fire_submission_id OR substr(s.id, 1, length(m.id) + 9) = 'monitor:' || m.id || ':')
ORDER BY s.rowid;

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

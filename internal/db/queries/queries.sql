-- name: CreateBotIfMissing :exec
INSERT INTO bots (id, name, model_provider, model_id, created_at)
VALUES (?, ?, '', '', ?)
ON CONFLICT (id) DO NOTHING;

-- name: UpdateBotSettings :exec
UPDATE bots SET
    name = @name,
    model_provider = @model_provider,
    model_id = @model_id,
    thinking_level = @thinking_level,
    fallback_provider = @fallback_provider,
    fallback_model_id = @fallback_model_id,
    instructions = @instructions,
    avatar = @avatar,
    context_window = @context_window
WHERE id = @id;

-- name: GetBot :one
SELECT * FROM bots WHERE id = ?;

-- name: GetBotAvatarImage :one
SELECT content_type, data FROM bot_avatars WHERE bot_id = ?;

-- name: SetBotAvatarImage :exec
INSERT INTO bot_avatars (bot_id, content_type, data) VALUES (@bot_id, @content_type, @data)
ON CONFLICT (bot_id) DO UPDATE SET content_type = excluded.content_type, data = excluded.data;

-- name: DeleteBotAvatarImage :exec
DELETE FROM bot_avatars WHERE bot_id = ?;

-- name: ListBots :many
-- Startup starts channels for these bots.
SELECT * FROM bots ORDER BY created_at, id;

-- name: BotRunningSessions :many
-- The sessions of each bot that have a pending input, Main included.
SELECT c.bot_id, CAST(count(DISTINCT c.id) AS INTEGER) AS sessions
FROM submissions s JOIN sessions c ON c.id = s.session_id
WHERE s.status = 'pending'
GROUP BY c.bot_id;

-- name: CreateBot :one
INSERT INTO bots (id, name, model_provider, model_id, thinking_level, fallback_provider, fallback_model_id, instructions, avatar, created_at, template_id, template_version, template_hash)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: UpdateBotTemplate :one
UPDATE bots SET
    instructions = @instructions,
    template_id = @template_id,
    template_version = @template_version,
    template_hash = @template_hash
WHERE id = @id
RETURNING *;

-- name: EnsureSession :one
-- The title and the settings are set only when the session is created.
INSERT INTO sessions (id, bot_id, channel_key, title, model_provider, model_id, thinking_level, created_at, project_id)
VALUES ((SELECT last_id + 1 FROM session_id_watermark WHERE id = 1), ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (bot_id, channel_key) DO UPDATE SET bot_id = excluded.bot_id
RETURNING *;

-- name: EnsureEmptySession :one
-- One write statement serializes concurrent opens and first-message admission.
INSERT INTO sessions (id, bot_id, channel_key, title, created_at, project_id)
VALUES (
    (SELECT last_id + 1 FROM session_id_watermark WHERE id = 1),
    @bot_id,
    coalesce((
        SELECT c.channel_key FROM sessions c
        WHERE c.bot_id = @bot_id AND c.channel_key LIKE 'chat:%'
            AND c.project_id IS sqlc.narg(project_id) AND c.parent_id IS NULL AND c.execution_id IS NULL AND c.forked_from IS NULL
            -- A Task wake marks a delivery Session, current or retired.
            AND NOT EXISTS (SELECT 1 FROM submissions s WHERE s.session_id = c.id AND s.source IN ('user', 'parent', 'automation', 'dream', 'task'))
        ORDER BY c.created_at DESC, c.id DESC LIMIT 1
    ), @channel_key),
    '', @created_at, sqlc.narg(project_id)
)
ON CONFLICT (bot_id, channel_key) DO UPDATE SET bot_id = excluded.bot_id
RETURNING *;

-- name: CreateRelatedSession :one
-- A child has a parent; a fork has forked_from and keeps the parent of its source.
-- Only a fork with copied history starts with a native execution.
INSERT INTO sessions (id, bot_id, channel_key, title, model_provider, model_id, thinking_level, cwd, runner_id, execution_id, forked_from, parent_id, created_at, project_id, workdir_explicit)
VALUES ((SELECT last_id + 1 FROM session_id_watermark WHERE id = 1), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: CreateDeliverySession :one
INSERT INTO sessions (id, bot_id, channel_key, title, runner_id, cwd, created_at, project_id)
VALUES ((SELECT last_id + 1 FROM session_id_watermark WHERE id = 1), @bot_id, @channel_key, @title, @runner_id, @cwd, @created_at, @project_id)
RETURNING *;

-- name: SetFirstSessionTitle :exec
UPDATE sessions SET title = ? WHERE id = ? AND title = '';

-- name: GetSession :one
SELECT * FROM sessions WHERE id = ?;

-- name: GetSessionByKey :one
SELECT * FROM sessions WHERE bot_id = ? AND channel_key = ?;

-- name: SetSessionSettings :exec
UPDATE sessions SET model_provider = ?, model_id = ?, thinking_level = ?
WHERE id = ? AND bot_id = ?;

-- name: SetExecution :exec
UPDATE sessions SET execution_id = ? WHERE id = ?;

-- name: CreateSubmission :execrows
-- A message whose ID or source key exists already is not stored again. An empty when_busy
-- keeps the column default, so only callers that choose a mode name one.
INSERT INTO submissions (id, session_id, content, attachments, source_key, origin, source, when_busy, status, created_at, channel_context, received_at)
VALUES (
    @id,
    @session_id,
    @content,
    @attachments,
    @source_key,
    @origin,
    @source,
    coalesce(nullif(CAST(@when_busy AS TEXT), ''), 'followUp'),
    'pending',
    @created_at,
    coalesce(nullif(CAST(@channel_context AS TEXT), ''), '{}'),
    -- Zero means the input was received when it was stored.
    coalesce(nullif(CAST(@received_at AS INTEGER), 0), @created_at)
)
ON CONFLICT DO NOTHING;

-- name: GetSubmission :one
SELECT * FROM submissions WHERE id = ?;

-- name: SettleSubmission :one
UPDATE submissions SET status = ?, answer = ?, reason = ?, settled_at = ?
WHERE id = ? AND status = 'pending'
RETURNING *;

-- name: WithdrawSubmission :execrows
-- A user withdraws one queued input. The settle worker can record the native abort first, so
-- that reason also qualifies. The receipt and its source key stay, so a redelivery does not run
-- the input. A withdrawn input has no reply to deliver to a channel.
UPDATE submissions SET status = 'unanswered', answer = NULL, reason = 'withdrawn',
    settled_at = coalesce(settled_at, @now)
WHERE id = @id AND source NOT IN ('task', 'reset')
AND (status = 'pending' OR (status = 'unanswered' AND reason = 'aborted'));

-- name: GetSubmissionReply :one
SELECT
    EXISTS (SELECT 1 FROM questions q WHERE q.source_submission_id = s.id) AS has_question,
    a.answer
FROM submissions s
LEFT JOIN cli_attempts a ON a.submission_id = s.id
WHERE s.id = ?;

-- name: ListPendingSubmissions :many
-- SQLite assigns rowids under the writer lock. An offline assignment keeps its place.
-- Only a running turn needs other inputs to pass a Task wake that waits for idle.
SELECT
    s.id,
    s.source,
    s.when_busy,
    s.created_at,
    s.admitted_at,
    s.session_id,
    c.bot_id,
    c.channel_key
FROM submissions s
JOIN sessions c ON c.id = s.session_id
WHERE s.status = 'pending' AND (CAST(@session_id AS INTEGER) = 0 OR s.session_id = @session_id)
AND NOT EXISTS (SELECT 1 FROM conversion_inputs i JOIN project_conversions j ON j.request_id = i.request_id
    WHERE i.submission_id = s.id AND j.phase IN ('draining','releasing'))
ORDER BY CASE WHEN s.source = 'task' AND s.admitted_at IS NULL THEN EXISTS (
    SELECT 1 FROM submissions running
    WHERE running.session_id = s.session_id AND running.status = 'pending' AND running.admitted_at IS NOT NULL
) ELSE 0 END, s.rowid;

-- name: ListSessionQueuedUserSubmissions :many
SELECT
    id,
    content,
    attachments,
    origin,
    when_busy,
    created_at
FROM submissions
WHERE session_id = ?
  AND source = 'user'
  AND status = 'pending'
  AND admitted_at IS NULL
  AND stop_requested = 0
ORDER BY received_at, id;

-- name: ListSessionSummaries :many
-- The sessions of one bot and its cross-Bot children, or all Work sessions.
WITH target_sessions AS (
    SELECT s0.id FROM sessions s0 WHERE CAST(@all_bots AS INTEGER) = 1
    UNION
    SELECT s1.id FROM sessions s1 WHERE CAST(@all_bots AS INTEGER) = 0 AND s1.bot_id = @bot_id
    UNION
    SELECT sc.id FROM sessions sc JOIN sessions sp ON sp.id = sc.parent_id
    WHERE CAST(@all_bots AS INTEGER) = 0 AND sp.bot_id = @bot_id
),
pending AS (
    SELECT session_id, count(*) AS total, min(admitted_at) AS started
    FROM submissions WHERE status = 'pending' GROUP BY session_id
),
last_settled AS (
    SELECT session_id, source, status, reason, settled_at
    FROM (
        SELECT s.session_id, s.source, s.status, s.reason, s.settled_at,
               row_number() OVER (PARTITION BY s.session_id ORDER BY s.settled_at DESC, s.rowid DESC) AS rn
        FROM submissions s
        WHERE s.status <> 'pending'
          AND (CAST(@all_bots AS INTEGER) = 1 OR s.session_id IN (SELECT id FROM target_sessions))
    )
    WHERE rn = 1
)
SELECT
    c.id, c.project_id,
    c.bot_id,
    a.name AS bot_name,
    CAST(coalesce((SELECT json_extract(pr.workdir, '$.runnerId') FROM projects pr WHERE pr.id = c.project_id), '') AS TEXT) AS project_runner_id,
    CAST(CASE WHEN c.model_id = '' THEN a.model_provider ELSE c.model_provider END AS TEXT) AS effective_provider,
    CAST(CASE WHEN c.model_id = '' THEN a.model_id ELSE c.model_id END AS TEXT) AS effective_model_id,
    p.bot_id AS parent_bot_id,
    pa.name AS parent_bot_name,
    c.channel_key,
    c.title,
    c.model_provider,
    c.model_id,
    c.thinking_level,
    CAST(coalesce((SELECT json_extract(pr.workdir, '$.path') FROM projects pr WHERE pr.id = c.project_id), '') AS TEXT) AS project_path,
    c.cwd,
    c.runner_id,
    c.created_at,
    c.parent_id,
    c.execution_id,
    CAST(c.execution_id IS NULL AND c.forked_from IS NULL AND NOT EXISTS (SELECT 1 FROM submissions u WHERE u.session_id = c.id) AS INTEGER) AS runner_editable,
    CAST(coalesce((SELECT r.automation_id FROM automation_runs r WHERE r.session_id = c.id LIMIT 1), '') AS TEXT) AS automation_id,
    CAST(max(
        c.created_at,
        coalesce((SELECT max(u.created_at) FROM submissions u WHERE u.session_id = c.id), c.created_at),
        coalesce(e.settled_at, c.created_at)
    ) AS INTEGER) AS last_activity_at,
    CAST(EXISTS (SELECT 1 FROM submissions u WHERE u.session_id = c.id AND u.source = 'user' AND u.origin = 'web') AS INTEGER) AS has_owner_message,
    CAST(coalesce(b.total, 0) AS INTEGER) AS pending,
    CAST(coalesce(b.started, 0) AS INTEGER) AS running_since,
    c.seen_at,
    e.source AS last_source,
    e.status AS last_status,
    e.reason AS last_reason,
    e.settled_at AS last_settled_at,
    tk.number AS task_number,
    tk.title AS task_title
FROM target_sessions ts
JOIN sessions c ON c.id = ts.id
JOIN active_profiles a ON a.id = coalesce((SELECT storage_key FROM session_storage b JOIN execution_domains d ON d.id=b.project_id WHERE session_id=c.id AND d.project_id IS c.project_id), c.bot_id)
LEFT JOIN sessions p ON p.id = c.parent_id
LEFT JOIN bots pa ON pa.id = p.bot_id
LEFT JOIN pending b ON b.session_id = c.id
-- The input that ended last decides the unread result.
LEFT JOIN last_settled e ON e.session_id = c.id
LEFT JOIN tasks tk ON tk.id = coalesce(
    (SELECT t.id FROM tasks t
     WHERE t.responsible_session_id = c.id
       AND t.status IN ('backlog', 'ready', 'in_progress', 'in_review')
       AND t.responsible_session_id IS NOT NULL
     LIMIT 1),
    (SELECT ts.task_id FROM task_sessions ts
     WHERE ts.session_id = c.id
     ORDER BY ts.linked_at DESC, ts.task_id DESC
     LIMIT 1)
)
WHERE (c.channel_key LIKE 'chat:%' OR c.parent_id IS NOT NULL)
    AND NOT EXISTS (SELECT 1 FROM submissions ds WHERE ds.session_id = c.id AND ds.source = 'dream')
    AND (c.parent_id IS NOT NULL OR c.forked_from IS NOT NULL OR EXISTS (
        SELECT 1 FROM submissions m WHERE m.session_id = c.id AND m.source IN ('user', 'parent', 'automation', 'task')
    ))
ORDER BY last_activity_at DESC, c.id DESC;

-- name: GetSessionDetails :one
SELECT
    c.id, c.project_id,
    p.bot_id AS parent_bot_id,
    pa.name AS parent_bot_name,
    c.channel_key,
    c.title,
    c.model_provider,
    c.model_id,
    c.thinking_level,
    CAST(CASE WHEN c.model_id = '' THEN b.model_provider ELSE c.model_provider END AS TEXT) AS effective_provider,
    CAST(CASE WHEN c.model_id = '' THEN b.model_id ELSE c.model_id END AS TEXT) AS effective_model_id,
    CAST(coalesce((SELECT json_extract(pr.workdir, '$.runnerId') FROM projects pr WHERE pr.id = c.project_id), '') AS TEXT) AS project_runner_id,
    CAST(coalesce((SELECT json_extract(pr.workdir, '$.path') FROM projects pr WHERE pr.id = c.project_id), '') AS TEXT) AS project_path,
    c.cwd,
    c.runner_id,
    c.created_at,
    c.parent_id,
    c.execution_id,
    -- Match the start guard in SetSessionRunner. The existing join checks all receipts.
    CAST(c.execution_id IS NULL AND c.forked_from IS NULL AND count(s.id) = 0 AS INTEGER) AS runner_editable,
    CAST(coalesce((SELECT r.automation_id FROM automation_runs r WHERE r.session_id = c.id LIMIT 1), '') AS TEXT) AS automation_id,
    CAST(coalesce(max(s.source = 'user' AND s.origin = 'web'), 0) AS INTEGER) AS has_owner_message,
    c.forked_from,
    f.title AS forked_from_title,
    f.channel_key AS forked_from_key,
    CAST(max(
        c.created_at,
        coalesce(max(s.created_at), c.created_at),
        coalesce(max(s.settled_at), c.created_at)
    ) AS INTEGER) AS updated_at,
    CAST(coalesce(sum(s.status = 'pending'), 0) AS INTEGER) AS pending,
    -- Admitted pending input is running. Other pending input waits in the queue.
    CAST(coalesce(min(CASE WHEN s.status = 'pending' THEN s.admitted_at END), 0) AS INTEGER) AS running_since,
    c.seen_at,
    e.status AS last_status,
    e.reason AS last_reason,
    e.settled_at AS last_settled_at,
    tk.number AS task_number,
    tk.title AS task_title
FROM sessions c
JOIN active_profiles b ON b.id = coalesce((SELECT storage_key FROM session_storage b JOIN execution_domains d ON d.id=b.project_id WHERE session_id=c.id AND d.project_id IS c.project_id), c.bot_id)
LEFT JOIN submissions s ON s.session_id = c.id
-- The input that ended last decides the unread result.
LEFT JOIN submissions e ON e.id = (
    SELECT x.id FROM submissions x WHERE x.session_id = c.id AND x.status <> 'pending'
    ORDER BY x.settled_at DESC, x.rowid DESC LIMIT 1
)
LEFT JOIN sessions f ON f.id = c.forked_from
LEFT JOIN sessions p ON p.id = c.parent_id
LEFT JOIN bots pa ON pa.id = p.bot_id
LEFT JOIN tasks tk ON tk.id = coalesce(
    (SELECT t.id FROM tasks t
     WHERE t.responsible_session_id = c.id
       AND t.status IN ('backlog', 'ready', 'in_progress', 'in_review')
       AND t.responsible_session_id IS NOT NULL
     LIMIT 1),
    (SELECT ts.task_id FROM task_sessions ts
     WHERE ts.session_id = c.id
     ORDER BY ts.linked_at DESC, ts.task_id DESC
     LIMIT 1)
)
WHERE c.id = ? AND c.bot_id = ? AND NOT EXISTS (SELECT 1 FROM submissions ds WHERE ds.session_id = c.id AND ds.source = 'dream')
GROUP BY c.id;

-- name: ListProviders :many
SELECT * FROM providers ORDER BY created_at;

-- name: GetProvider :one
SELECT * FROM providers WHERE id = ?;

-- name: UpsertProvider :exec
INSERT INTO providers (id, name, api, base_url, api_key, models, created_at, command, runner_id, args, model_configs, directory_id, legacy_route, connection, session_token)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET
    name = excluded.name,
    api = excluded.api,
    base_url = excluded.base_url,
    api_key = excluded.api_key,
    models = excluded.models,
    command = excluded.command,
    runner_id = excluded.runner_id,
    args = excluded.args,
    model_configs = excluded.model_configs,
    directory_id = excluded.directory_id,
    legacy_route = excluded.legacy_route,
    connection = excluded.connection,
    session_token = excluded.session_token;

-- name: DeleteProvider :exec
DELETE FROM providers WHERE id = ?;

-- name: GetTelegramSettings :one
SELECT * FROM telegram_settings WHERE channel_id = ?;

-- name: SetTelegramSettings :one
INSERT INTO telegram_settings (channel_id, token, allowed_users, options, webhook_url, webhook_secret)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (channel_id) DO UPDATE SET token = excluded.token, allowed_users = excluded.allowed_users, options = excluded.options, pairing_code = '', pairing_expires = 0,
webhook_url = excluded.webhook_url, webhook_secret = excluded.webhook_secret,
retry_at = CASE WHEN substr(token, 1, instr(token, ':') - 1) = substr(excluded.token, 1, instr(excluded.token, ':') - 1) THEN retry_at ELSE 0 END
RETURNING retry_at;

-- name: DeleteTelegramSettings :exec
DELETE FROM telegram_settings WHERE channel_id = ?;

-- name: CreateAccessTokenIfMissing :exec
INSERT INTO access_token (id, token) VALUES (1, ?) ON CONFLICT (id) DO NOTHING;

-- name: GetAccessToken :one
SELECT token FROM access_token WHERE id = 1;

-- name: CreateDream :exec
INSERT INTO dreams (id, bot_id, through_settled_at, through_id, created_at)
VALUES (?, ?, ?, ?, ?);

-- name: LatestDream :one
-- The newest dream of a bot. status is NULL when its message was never stored.
SELECT
    d.id,
    d.created_at,
    s.status
FROM dreams d
LEFT JOIN submissions s ON s.id = d.id
WHERE d.bot_id = ?
ORDER BY d.created_at DESC, d.id DESC
LIMIT 1;

-- name: DreamBoundary :one
-- Where the newest done dream of a bot stopped reading.
SELECT
    d.through_settled_at,
    d.through_id
FROM dreams d
JOIN submissions s ON s.id = d.id
WHERE d.bot_id = ? AND s.status = 'done'
ORDER BY d.created_at DESC, d.id DESC
LIMIT 1;

-- name: ListDreamInput :many
-- The settled messages of a bot's sessions after a dream boundary, oldest first.
SELECT
    s.id,
    s.content,
    s.status,
    s.answer,
    s.reason,
    s.created_at,
    CAST(s.settled_at AS INTEGER) AS settled_at,
    c.id AS session_id,
    c.title
FROM submissions s
JOIN sessions c ON c.id = s.session_id
WHERE
    c.bot_id = @bot_id
    AND c.project_id IS NULL
    AND c.parent_id IS NULL AND NOT EXISTS (SELECT 1 FROM submissions ds WHERE ds.session_id = c.id AND ds.source = 'dream')
    AND s.source IN ('user', 'parent', 'automation', 'dream')
    AND s.status != 'pending'
    AND (s.settled_at > @after_settled_at OR (s.settled_at = @after_settled_at AND s.id > @after_id))
ORDER BY s.settled_at, s.id
LIMIT @max_rows;

-- name: ListBotIDs :many
SELECT id FROM bots ORDER BY id;

-- name: CreateAutomation :exec
INSERT INTO automations (
    id, bot_id, name, prompt, schedule, time_zone, enabled, next_due_at, created_at, updated_at, cwd, notification_route, runner_id, session, target_session_id, notification_target, project_id
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateAutomation :execrows
UPDATE automations SET
    cwd = ?, name = ?, prompt = ?, schedule = ?, time_zone = ?, session = ?, enabled = ?, next_due_at = ?,
    notification_route = ?, notification_target = ?, runner_id = ?, updated_at = ?, target_session_id = ?
WHERE id = ? AND bot_id = ?;

-- name: GetAutomation :one
SELECT * FROM automations WHERE id = ? AND bot_id = ?;

-- name: ListAllAutomations :many
SELECT a.* FROM automations a JOIN active_profiles b ON b.id = a.bot_id
WHERE (CAST(@bot_filter AS TEXT) = '' OR a.bot_id = @bot_filter)
  AND (CAST(@project_filter AS TEXT) = '' OR (@project_filter = 'none' AND a.project_id IS NULL) OR a.project_id = @project_filter)
ORDER BY a.created_at, a.id;

-- name: ListDueAutomations :many
SELECT a.* FROM automations a JOIN active_profiles b ON b.id = a.bot_id
WHERE a.enabled = 1 AND a.next_due_at <= ? ORDER BY a.next_due_at;

-- name: SetAutomationNextDue :execrows
UPDATE automations SET next_due_at = @next_due_at
WHERE id = @id AND next_due_at = @expected_due_at AND updated_at = @expected_updated_at
  AND schedule = @expected_schedule AND time_zone = @expected_time_zone AND enabled = 1;

-- name: DeleteAutomationRuns :exec
DELETE FROM automation_runs WHERE automation_id = ?;

-- name: DeleteAutomation :exec
DELETE FROM automations WHERE id = ? AND bot_id = ?;

-- name: CreateAutomationRun :execrows
-- A run for a scheduled time that has a run already is not stored again.
INSERT INTO automation_runs (id, automation_id, due_at, status, reason, created_at, runner_id, cwd)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT DO NOTHING;

-- name: ListAutomationRuns :many
-- The newest runs of an automation, with the message of each started run.
SELECT
    r.id,
    r.due_at,
    r.status,
    r.reason,
    r.created_at, r.outcome, r.summary, r.change_key, r.duplicate, r.runner_id, r.cwd, r.notification_note,
    s.status AS message_status,
    s.reason AS message_reason,
    s.session_id AS session_id,
    s.admitted_at, s.settled_at
FROM automation_runs r
LEFT JOIN submissions s ON s.id = r.id
WHERE r.automation_id = sqlc.arg(automation_id)
ORDER BY r.created_at DESC, r.id DESC
LIMIT sqlc.arg(row_limit);

-- name: GetSessionOwner :one
-- The Dream or the Automation that owns a Session. Both are empty for a chat.
SELECT
    CAST(coalesce((SELECT ds.id FROM submissions ds WHERE ds.session_id = @id AND ds.source = 'dream' LIMIT 1), '') AS TEXT) AS dream_id,
    CAST(coalesce((SELECT r.automation_id FROM automation_runs r WHERE r.session_id = @id LIMIT 1), '') AS TEXT) AS automation_id;

-- name: GetLatestAutomationSession :one
-- The newest Automation-owned Session, for reuse mode.
SELECT c.* FROM automation_runs r
JOIN sessions c ON c.id = r.session_id
WHERE r.automation_id = ? AND r.session_id IS NOT NULL
ORDER BY r.created_at DESC, r.rowid DESC
LIMIT 1;

-- name: SetAutomationRunSession :exec
UPDATE automation_runs SET session_id = @session_id WHERE id = @id;

-- name: ListAutomationTargetCandidates :many
SELECT * FROM sessions WHERE bot_id = ? ORDER BY created_at DESC, id DESC;

-- name: CountBoundAutomationPending :one
SELECT count(*) FROM automation_runs r
JOIN submissions s ON s.id = r.id
WHERE r.automation_id = ? AND s.status = 'pending';

-- name: SetTelegramPairing :exec
UPDATE telegram_settings SET pairing_code = ?, pairing_expires = ? WHERE channel_id = ?;

-- name: PairTelegramOwner :one
UPDATE telegram_settings
SET allowed_users = CAST(sqlc.arg(user_id) AS TEXT),
    pairing_code = '', pairing_expires = 0
WHERE channel_id = sqlc.arg(channel_id) AND allowed_users = '' AND token = sqlc.arg(token) AND pairing_code = sqlc.arg(code)
    AND pairing_code <> '' AND pairing_expires > sqlc.arg(now)
RETURNING allowed_users;

-- name: CountPendingSession :one
SELECT count(*) FROM submissions WHERE session_id = ? AND status = 'pending';

-- name: CountPendingSessionExcluding :one
SELECT count(*) FROM submissions
WHERE session_id = @session_id AND status = 'pending'
  AND id NOT IN (SELECT value FROM json_each(@exclude_ids));

-- name: CountQueuedSession :one
SELECT count(*) FROM submissions WHERE session_id = ? AND status = 'pending' AND admitted_at IS NULL;

-- name: AdmitSubmission :exec
UPDATE submissions SET admitted_at = ? WHERE id = ? AND admitted_at IS NULL;

-- name: RequestExecutionAbort :exec
UPDATE sessions SET abort_pending = 1 WHERE id = ?;

-- name: FinishExecutionAbort :exec
UPDATE sessions SET abort_pending = 0 WHERE id = ?;

-- name: ListPendingExecutionAborts :many
SELECT c.id, c.bot_id, c.execution_id FROM sessions c
WHERE c.abort_pending = 1;

-- name: SetSessionLocation :exec
UPDATE sessions SET runner_id = ?, cwd = ? WHERE id = ? AND bot_id = ?;

-- name: SetSessionLocationExplicit :exec
UPDATE sessions SET runner_id = @runner_id, cwd = @cwd, workdir_explicit = @workdir_explicit WHERE id = @id AND bot_id = @bot_id;

-- name: SetSessionCwd :exec
UPDATE sessions SET cwd = ? WHERE id = ? AND bot_id = ?;

-- name: ListRecentWorkdirs :many
WITH activity AS (
    SELECT c.cwd, c.id, max(
        c.created_at,
        coalesce(max(s.created_at), c.created_at),
        coalesce(max(s.settled_at), c.created_at)
    ) AS updated_at
    FROM sessions c
    LEFT JOIN submissions s ON s.session_id = c.id
    WHERE c.bot_id = ? AND c.cwd <> ''
    GROUP BY c.id
)
SELECT cwd FROM activity
GROUP BY cwd
ORDER BY max(updated_at) DESC, max(id) DESC;

-- name: GetAutomationRun :one
SELECT * FROM automation_runs WHERE id = ?;

-- name: GetPreviousFinishedAutomationRun :one
-- Choose the preceding run in run-list order, not the preceding failure. Skip active runs.
SELECT sqlc.embed(prior), s.status AS execution_status, s.reason AS execution_reason
FROM automation_runs current
JOIN automation_runs prior ON prior.automation_id = current.automation_id
LEFT JOIN submissions s ON s.id = prior.id
WHERE current.id = sqlc.arg(run_id)
  AND (prior.created_at, prior.id) < (current.created_at, current.id)
  AND (prior.status IN ('skipped', 'failed') OR s.status IN ('done', 'unanswered'))
ORDER BY prior.created_at DESC, prior.id DESC
LIMIT 1;

-- name: SetAutomationRunNotificationNote :exec
UPDATE automation_runs SET notification_note = ? WHERE id = ?;

-- name: ReportAutomationRun :execrows
UPDATE automation_runs SET outcome = @outcome, summary = @summary, change_key = @change_key
WHERE automation_runs.id = @id AND automation_runs.outcome = '' AND automation_runs.status = 'started'
    AND EXISTS (SELECT 1 FROM submissions WHERE id = @id AND status = 'pending');

-- name: FinalizeAutomationRun :exec
UPDATE automation_runs SET
    outcome = CASE WHEN NOT (CAST(@execution_status AS TEXT) = 'done') OR outcome = '' THEN 'failed' ELSE outcome END,
    summary = CASE
        WHEN NOT (CAST(@execution_status AS TEXT) = 'done') THEN @failure
        WHEN outcome = '' THEN 'run ended without automation_report'
        ELSE summary END,
    status = CASE WHEN NOT (CAST(@execution_status AS TEXT) = 'done') OR outcome IN ('', 'failed') THEN 'failed' ELSE status END,
    reason = CASE
        WHEN NOT (CAST(@execution_status AS TEXT) = 'done') THEN @failure
        WHEN outcome = '' THEN 'run ended without automation_report'
        WHEN outcome = 'failed' THEN summary
        ELSE reason END,
    duplicate = CASE WHEN (CAST(@execution_status AS TEXT) = 'done') AND outcome <> '' AND change_key <> '' AND EXISTS (
        SELECT 1 FROM automation_runs prior JOIN submissions s ON s.id = prior.id
        WHERE prior.automation_id = automation_runs.automation_id
            AND prior.id <> automation_runs.id AND prior.change_key = automation_runs.change_key
            AND prior.outcome = automation_runs.outcome AND s.status = 'done'
    ) THEN 1 ELSE 0 END
WHERE automation_runs.id = @id AND automation_runs.status = 'started';

-- name: GetOnePassword :one
SELECT mode, connect_host, connect_token, service_account_token FROM one_password WHERE id = 1;

-- name: SetOnePassword :exec
INSERT INTO one_password (id, mode, connect_host, connect_token, service_account_token)
VALUES (1, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET mode = excluded.mode, connect_host = excluded.connect_host,
    connect_token = excluded.connect_token, service_account_token = excluded.service_account_token;

-- name: ListBoardSessions :many
-- Read each Session under its own Bot. Keep Main first, then the order of ListSessionSummaries.
WITH pending AS (
    SELECT session_id, count(*) AS total, min(admitted_at) AS started
    FROM submissions WHERE status = 'pending' GROUP BY session_id
),
last_settled AS (
    SELECT session_id, status, reason, settled_at
    FROM (
        SELECT s.session_id, s.status, s.reason, s.settled_at,
               row_number() OVER (PARTITION BY s.session_id ORDER BY s.settled_at DESC, s.rowid DESC) AS rn
        FROM submissions s
        WHERE s.status <> 'pending'
    )
    WHERE rn = 1
)
SELECT c.id, c.bot_id, c.channel_key,
    CAST(coalesce((SELECT pr.name FROM projects pr WHERE pr.main_session_id = c.id), c.title) AS TEXT) AS title, c.parent_id, c.execution_id, c.seen_at,
    c.runner_id, CAST(coalesce((SELECT json_extract(pr.workdir, '$.runnerId') FROM projects pr WHERE pr.id = c.project_id), '') AS TEXT) AS project_runner_id,
    CAST(p.session_id IS NOT NULL AS INTEGER) AS busy,
    CAST(coalesce(p.started, 0) AS INTEGER) AS running_since,
    CAST(max(c.created_at, coalesce((
        SELECT x.created_at FROM submissions x WHERE x.session_id = c.id ORDER BY x.created_at DESC LIMIT 1
    ), c.created_at), coalesce(e.settled_at, c.created_at)) AS INTEGER) AS updated_at,
    e.status AS last_status, e.reason AS last_reason, e.settled_at AS last_settled_at,
    CAST(EXISTS (SELECT 1 FROM submissions u WHERE u.session_id = c.id AND u.source = 'user' AND u.origin = 'web') AS INTEGER) AS has_owner_message,
    CAST(coalesce((SELECT r.automation_id FROM automation_runs r WHERE r.session_id = c.id LIMIT 1), '') AS TEXT) AS automation_id
FROM sessions c
JOIN bots b ON b.id = c.bot_id
LEFT JOIN pending p ON p.session_id = c.id
LEFT JOIN last_settled e ON e.session_id = c.id
WHERE NOT EXISTS (SELECT 1 FROM submissions ds WHERE ds.session_id = c.id AND ds.source = 'dream')
  AND (c.channel_key = 'main' OR c.parent_id IS NOT NULL OR c.project_id IS NOT NULL OR
       (c.channel_key LIKE 'chat:%' AND (c.forked_from IS NOT NULL OR EXISTS (
           SELECT 1 FROM submissions m WHERE m.session_id = c.id AND m.source IN ('user', 'parent', 'automation', 'task')
       ))))
ORDER BY b.created_at, b.id, c.channel_key = 'main' DESC, updated_at DESC, c.id DESC;

-- name: GetLiveState :one
SELECT c.id, c.parent_id, c.execution_id,
    CAST(EXISTS (SELECT 1 FROM submissions s WHERE s.session_id = c.id AND s.status = 'pending') AS INTEGER) AS busy,
    CAST(coalesce((SELECT q.status FROM questions q
        WHERE q.session_id = c.id AND q.status IN ('open', 'answered') ORDER BY q.rowid DESC LIMIT 1), '') AS TEXT) AS question_status
FROM sessions c
WHERE c.id = ? AND c.bot_id = ?
  AND NOT EXISTS (SELECT 1 FROM submissions ds WHERE ds.session_id = c.id AND ds.source = 'dream');

-- name: ListBoardAutomations :many
-- A missing or inaccessible target needs a new binding. Do not use its model.
SELECT a.id, a.bot_id, a.name, a.enabled, a.session, a.target_session_id,
    b.model_provider, b.model_id, b.fallback_provider, b.fallback_model_id,
    c.id AS target_id, c.model_provider AS target_provider, c.model_id AS target_model
FROM automations a JOIN active_profiles b ON b.id = a.bot_id
LEFT JOIN sessions c ON c.id = a.target_session_id AND coalesce((SELECT storage_key FROM session_storage WHERE session_id=c.id),c.bot_id) = a.bot_id AND c.project_id IS a.project_id
    AND NOT EXISTS (SELECT 1 FROM submissions ds WHERE ds.session_id = c.id AND ds.source = 'dream')
ORDER BY b.created_at, b.id, a.created_at, a.id;

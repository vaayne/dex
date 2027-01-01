-- name: CreateParentTurn :execrows
-- A turn that the parent session sends. It has no reply route, so it stays out of user channels
-- and routine creation. A turn whose ID exists already is not stored again.
INSERT INTO submissions (id, session_id, content, attachments, origin, source, when_busy, parent_request_id, status, created_at, session_sender_id)
VALUES (@id, @session_id, @content, 'null', '', 'parent', @when_busy, @parent_request_id, 'pending', @created_at, sqlc.narg(session_sender_id))
ON CONFLICT DO NOTHING;

-- name: ListSessions :many
-- The children of the caller, of any bot, and with all_sessions the sessions of one bot or of every
-- bot, newest activity first. A row names the parent. The list leaves out dreams.
SELECT
    c.id,
    c.bot_id,
    a.name AS bot_name,
    c.title,
    c.model_provider,
    c.model_id,
    c.parent_id,
    CAST(max(
        c.created_at,
        coalesce((SELECT max(s.created_at) FROM submissions s WHERE s.session_id = c.id), c.created_at),
        coalesce((SELECT max(s.settled_at) FROM submissions s WHERE s.session_id = c.id), c.created_at)
    ) AS INTEGER) AS updated_at,
    CAST((SELECT count(*) FROM submissions s WHERE s.session_id = c.id AND s.status = 'pending') AS INTEGER) AS pending
FROM sessions c
JOIN bots a ON a.id = c.bot_id
WHERE (c.project_id = sqlc.narg(project_id) OR sqlc.narg(project_id) IS NULL)
    AND NOT EXISTS (SELECT 1 FROM submissions ds WHERE ds.session_id = c.id AND ds.source = 'dream')
    AND (c.parent_id = @parent_id OR (
        CAST(@all_sessions AS INTEGER) = 1
        AND (CAST(@all_bots AS INTEGER) = 1 OR c.bot_id = @bot_id)
    ))
ORDER BY updated_at DESC, c.id DESC
LIMIT @max_rows;

-- name: PendingCount :one
SELECT CAST(count(*) AS INTEGER) FROM submissions WHERE session_id = ? AND status = 'pending';

-- name: LatestTurn :one
SELECT s.id, s.origin, s.status, s.reason, s.answer, s.created_at, s.settled_at
FROM submissions s
WHERE s.session_id = ? AND s.source IN ('user', 'parent', 'automation', 'dream')
ORDER BY s.rowid DESC LIMIT 1;

-- name: GetTurn :one
-- A turn is an input of a person or a session. The wake-up of a background command is a turn too: a
-- parent reads it when the result of a child session cut its answer. It stays a non-user input,
-- and ListTurns does not list it.
SELECT s.id, s.session_id, s.content, s.origin, s.status, s.reason, s.answer, s.created_at, s.settled_at
FROM submissions s
WHERE s.id = ? AND (s.source IN ('user', 'parent', 'automation', 'dream') OR (s.source = 'wake' AND s.id LIKE 'background:%'));

-- name: ListTurns :many
-- The turns of a session, newest first. A non-empty before is the turn ID that the page follows.
SELECT s.id, s.content, s.origin, s.status, s.reason, s.answer, s.created_at, s.settled_at
FROM submissions s
WHERE s.session_id = @session_id AND s.source IN ('user', 'parent', 'automation', 'dream')
    AND (CAST(@before AS TEXT) = '' OR s.rowid < (SELECT x.rowid FROM submissions x WHERE x.id = @before))
ORDER BY s.rowid DESC
LIMIT @max_rows;

-- name: SearchTurns :many
-- A turn matches when every non-empty word is a substring of its input or its answer. The caller
-- lowercases ASCII letters of the words, and lower() does the same for the text.
SELECT s.id, s.session_id, c.bot_id, a.name AS bot_name, c.title, s.content, s.answer, s.created_at
FROM submissions s
JOIN sessions c ON c.id = s.session_id
JOIN bots a ON a.id = c.bot_id
WHERE (c.project_id = sqlc.narg(project_id) OR sqlc.narg(project_id) IS NULL)
    AND s.source IN ('user', 'parent', 'automation')
    AND s.id <> @excluded_turn_id
    AND (CAST(@all_bots AS INTEGER) = 1 OR c.bot_id = @bot_id)
    AND (CAST(@session_id AS INTEGER) = 0 OR c.id = @session_id)
    AND s.created_at >= @since
    AND (CAST(@w1 AS TEXT) = '' OR instr(lower(s.content), CAST(@w1 AS TEXT)) > 0 OR instr(lower(coalesce(s.answer, '')), CAST(@w1 AS TEXT)) > 0)
    AND (CAST(@w2 AS TEXT) = '' OR instr(lower(s.content), CAST(@w2 AS TEXT)) > 0 OR instr(lower(coalesce(s.answer, '')), CAST(@w2 AS TEXT)) > 0)
    AND (CAST(@w3 AS TEXT) = '' OR instr(lower(s.content), CAST(@w3 AS TEXT)) > 0 OR instr(lower(coalesce(s.answer, '')), CAST(@w3 AS TEXT)) > 0)
    AND (CAST(@w4 AS TEXT) = '' OR instr(lower(s.content), CAST(@w4 AS TEXT)) > 0 OR instr(lower(coalesce(s.answer, '')), CAST(@w4 AS TEXT)) > 0)
    AND (CAST(@w5 AS TEXT) = '' OR instr(lower(s.content), CAST(@w5 AS TEXT)) > 0 OR instr(lower(coalesce(s.answer, '')), CAST(@w5 AS TEXT)) > 0)
    AND (CAST(@w6 AS TEXT) = '' OR instr(lower(s.content), CAST(@w6 AS TEXT)) > 0 OR instr(lower(coalesce(s.answer, '')), CAST(@w6 AS TEXT)) > 0)
ORDER BY s.rowid DESC
LIMIT @max_rows;

-- name: CreateTurnResult :execrows
-- The result of a parent turn goes to the parent session as a child input
-- with no reply route. The ID follows the turn, so a replay does not store a second result.
INSERT INTO submissions (id, session_id, content, attachments, source_key, origin, source, status, created_at, result_child_id, native_answer_id, channel_context, channel_revoked)
SELECT @id, c.parent_id, @content, 'null', @id, '', 'child', 'pending', @created_at, c.id, sqlc.narg(native_answer_id), '{}', 0
FROM submissions turn
JOIN sessions c ON c.id = turn.session_id
WHERE turn.id = @turn_id AND c.parent_id IS NOT NULL
ON CONFLICT (result_child_id, native_answer_id) DO NOTHING;

-- name: CreateInternalSessionResult :execrows
INSERT INTO submissions (id, session_id, content, attachments, source_key, origin, source, status, created_at, result_child_id)
VALUES (@id, @session_id, @content, 'null', @id, '', 'child', 'pending', @created_at, @result_child_id)
ON CONFLICT DO NOTHING;

-- name: MarkSubmissionReportedFinal :execrows
-- A final report ends its turn and already carried the outcome to the parent, so the settlement of
-- that turn must not repeat it as an empty result.
UPDATE submissions SET reported_final = 1 WHERE id = @id AND reported_final = 0;

-- name: ListRecoveryChildren :many
-- The child sessions with a pending parent turn. Recovery reads the native state of each pending
-- input, because the admission receipt and the native admission are not one transaction.
SELECT DISTINCT c.id, c.bot_id, c.execution_id
FROM submissions s
JOIN sessions c ON c.id = s.session_id
WHERE s.status = 'pending' AND s.parent_request_id IS NOT NULL
    AND c.parent_id IS NOT NULL AND c.execution_id IS NOT NULL
ORDER BY c.id;

-- name: ListChannelChildren :many
-- Two converted Bots can share a Coordinator without sharing a Channel.
SELECT c.* FROM sessions c
WHERE c.parent_id = @parent_id AND c.bot_id = @bot_id
  AND (SELECT storage_key FROM session_storage WHERE session_id=c.id)
      IS (SELECT storage_key FROM session_storage WHERE session_id=c.parent_id)
ORDER BY c.id DESC
LIMIT 50;

-- name: GetChildWorkflowSource :one
SELECT s.* FROM submissions s
WHERE s.session_id = @child_id AND s.parent_request_id IS NOT NULL
ORDER BY s.rowid LIMIT 1;

-- name: ListChildPending :many
SELECT id, parent_request_id IS NOT NULL AS from_parent, stop_requested
FROM submissions
WHERE session_id = ? AND status = 'pending'
AND NOT EXISTS (SELECT 1 FROM conversion_inputs i WHERE i.submission_id = submissions.id)
ORDER BY rowid;

-- name: ListStopPendingSessions :many
SELECT session_id FROM submissions WHERE stop_requested = 1 AND status = 'pending'
UNION SELECT session_id FROM main_turn_stops
UNION SELECT id FROM sessions WHERE abort_pending = 1;

-- name: ListRecoveryParentInputStops :many
SELECT s.id, c.bot_id, c.execution_id
FROM submissions s JOIN sessions c ON c.id = s.session_id
WHERE s.stop_requested = 1 AND s.status = 'pending' AND c.execution_id IS NOT NULL;

-- name: ListParentInputStops :many
SELECT id FROM submissions WHERE session_id = ? AND stop_requested = 1 AND status = 'pending' ORDER BY rowid;

-- name: FinishParentInputStop :exec
UPDATE submissions SET stop_requested = 0 WHERE id = ?;

-- name: MarkSessionSeen :execrows
-- The Owner saw the Session. Only a turn that ended after the last visit changes the row.
UPDATE sessions SET seen_at = @seen_at
WHERE sessions.id = @id AND sessions.bot_id = @bot_id AND sessions.seen_at < coalesce(
    (SELECT max(s.settled_at) FROM submissions s WHERE s.session_id = sessions.id), 0
);

-- name: CreateSessionWake :execrows
-- Process and Monitor events inherit the source route, never its reply or
-- parent authority. The event ID, not a new request ID, fences retries.
INSERT INTO submissions (id, session_id, content, attachments, source_key, origin, source, status, created_at, channel_context, when_busy)
SELECT @id, c.id, @content, 'null', @id, s.origin, 'wake', 'pending', @created_at, s.channel_context, 'followUp'
FROM submissions s JOIN sessions c ON c.id = s.session_id JOIN bots b ON b.id = c.bot_id
WHERE s.id = @source_id AND c.id = @session_id
ON CONFLICT DO NOTHING;

-- name: ListDescendantSessions :many
-- Returns the root session and all non-automation, non-task-delivery descendant sessions along parent_id.
WITH RECURSIVE tree(id, title, depth) AS (
    SELECT root.id, root.title, 0
    FROM sessions root
    WHERE root.id = @session_id AND (CAST(@bot_id AS TEXT) = '' OR root.bot_id = @bot_id)
    UNION ALL
    SELECT s.id, s.title, t.depth + 1
    FROM sessions s
    JOIN tree t ON s.parent_id = t.id
    WHERE t.depth < 32
        AND NOT EXISTS (SELECT 1 FROM automation_runs r WHERE r.session_id = s.id)
        AND NOT EXISTS (SELECT 1 FROM tasks tk WHERE tk.responsible_session_id = s.id)
)
SELECT tree.id, tree.title FROM tree;

-- name: MarkWorkSeen :execrows
WITH selected AS (
    SELECT json_extract(value, '$.id') AS id,
        json_extract(value, '$.botId') AS bot_id,
        json_extract(value, '$.seenAt') AS seen_at
    FROM json_each(@selections)
), versions AS (
    SELECT id, bot_id, max(seen_at) AS seen_at FROM selected GROUP BY id, bot_id
)
UPDATE sessions
SET seen_at = min(versions.seen_at, @now,
    coalesce((SELECT max(s.settled_at) FROM submissions s WHERE s.session_id = sessions.id), 0))
FROM versions
WHERE sessions.id = versions.id AND sessions.bot_id = versions.bot_id
  AND channel_key LIKE 'chat:%' AND parent_id IS NULL
  AND NOT EXISTS (SELECT 1 FROM submissions d WHERE d.session_id = sessions.id AND d.source = 'dream')
  AND sessions.seen_at < min(versions.seen_at, @now,
    coalesce((SELECT max(s.settled_at) FROM submissions s WHERE s.session_id = sessions.id), 0));

-- name: ListMainPreviews :many
-- Compare the last input with the last reply. A queued input can precede
-- the reply to an earlier turn. Never expose wake, task or tool payloads.
SELECT c.bot_id,
    CAST(coalesce(a.settled_at, 0) > c.seen_at AS INTEGER) AS unread,
    CAST(substr(CASE WHEN a.settled_at >= u.created_at THEN a.answer ELSE u.content END, 1, 160) AS TEXT) AS preview,
    CAST(max(u.created_at, coalesce(a.settled_at, 0)) AS INTEGER) AS message_at
FROM sessions c
JOIN bots b ON b.id = c.bot_id
JOIN submissions u ON u.rowid = (
    SELECT x.rowid FROM submissions x WHERE x.session_id = c.id AND x.source = 'user' AND x.reason IS NOT 'withdrawn'
    ORDER BY x.created_at DESC, x.rowid DESC LIMIT 1
)
LEFT JOIN submissions a ON a.rowid = (
    SELECT x.rowid FROM submissions x WHERE x.session_id = c.id AND x.status <> 'pending'
        AND x.source = 'user' AND trim(x.answer) <> ''
    ORDER BY x.settled_at DESC, x.rowid DESC LIMIT 1
)
WHERE c.channel_key = 'main';

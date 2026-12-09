-- name: GetSessionByExecution :one
SELECT * FROM sessions WHERE bot_id = ? AND channel_key NOT LIKE 'retired-telegram:%' AND execution_id = ?;

-- name: ListSessionsForStop :many
-- Stop reaches the session and its descendants at any level that have pending input that their
-- parent started. The walk passes through an idle child, so Stop also reaches the children that it
-- waits for. The descendants can belong to different bots.
-- A descendant with only user input is not reached.
WITH RECURSIVE tree(id) AS (
    SELECT root.id FROM sessions root WHERE root.id = @session_id AND root.bot_id = @bot_id
    UNION
    SELECT child.id FROM sessions child JOIN tree ON child.parent_id = tree.id
)
SELECT sessions.* FROM sessions
JOIN tree ON tree.id = sessions.id
WHERE sessions.channel_key NOT LIKE 'retired-telegram:%' AND (
    sessions.id = @session_id
    OR EXISTS (
    SELECT 1 FROM submissions s WHERE s.session_id = sessions.id AND s.status = 'pending'
        AND s.parent_request_id IS NOT NULL
))
ORDER BY sessions.id;

-- name: ListChildrenStoppedByParent :many
-- The children that Stop on their parent reaches. Keep the per-child rule equal to
-- ListSessionsForStop: the web UI shows Stop on a parent page only for these.
SELECT sessions.id FROM sessions
JOIN sessions parent ON parent.id = sessions.parent_id
WHERE (sessions.bot_id = @bot_id OR parent.bot_id = @bot_id)
AND sessions.channel_key NOT LIKE 'retired-telegram:%' AND parent.channel_key NOT LIKE 'retired-telegram:%' AND EXISTS (
    SELECT 1 FROM submissions s WHERE s.session_id = sessions.id AND s.status = 'pending'
        AND s.parent_request_id IS NOT NULL
);

-- name: StopSessionSubmissions :execrows
UPDATE submissions SET status = 'unanswered', reason = 'stopped', settled_at = @now
WHERE session_id = @session_id AND status = 'pending';

-- name: StopSubmission :execrows
-- Stop ends one pending input that native execution withdrew.
UPDATE submissions SET status = 'unanswered', reason = 'stopped', settled_at = @now
WHERE id = @id AND status = 'pending';

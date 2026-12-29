-- name: GetUnadmittedTaskWake :one
SELECT * FROM submissions WHERE session_id = ? AND source = 'task' AND status = 'pending' AND admitted_at IS NULL;

-- name: CreateTaskWake :exec
-- A Task wake has no reply route. Its content stays mutable until admission freezes it.
INSERT INTO submissions (id, session_id, content, attachments, source_key, origin, source, when_busy, status, created_at, channel_context, user_id)
VALUES (@id, @session_id, @content, 'null', @id, '', 'task', @when_busy, 'pending', @created_at, '{}', (SELECT user_id FROM sessions WHERE id = @session_id));

-- name: UpdateUnadmittedTaskWake :exec
UPDATE submissions
SET content = @content,
    when_busy = CASE WHEN when_busy = 'steer' OR @when_busy = 'steer' THEN 'steer' ELSE when_busy END
WHERE id = @id AND source = 'task' AND status = 'pending' AND admitted_at IS NULL;

-- name: FreezeTaskWake :exec
-- Native admission freezes content and attachments. Later pointers then queue a new wake.
UPDATE submissions SET content = @content, attachments = @attachments, admitted_at = @admitted_at
WHERE id = @id AND source = 'task' AND status = 'pending' AND admitted_at IS NULL;

-- name: ClearTaskWakeAssociation :exec
DELETE FROM task_inputs WHERE submission_id = ?;

-- name: CreateMainAttentionWake :execrows
-- Route Task attention to the Assignee Bot's Main session.
INSERT INTO submissions (id, session_id, content, attachments, source_key, origin, source, when_busy, status, created_at, channel_context, user_id)
SELECT @id, s.id, @content, 'null',
    CASE WHEN CAST(@account AS INTEGER) = 1 THEN @id ELSE NULL END,
    '', 'wake', 'followUp', 'pending', @created_at, '{}', s.user_id
FROM sessions s WHERE s.id = @session_id AND (
    CAST(@account AS INTEGER) = 0 OR EXISTS (
        SELECT 1 FROM task_delivery_grants g
        WHERE g.task_id = @task_id AND g.generation = @generation AND g.user_id = s.user_id AND g.grant <> ''
    )
)
ON CONFLICT DO NOTHING;

-- name: AccountTaskAttentionGrant :one
-- Historical wakes have no source key. Only the original Task generation can authorize this receipt.
SELECT g.grant FROM submissions n
JOIN sessions s ON s.id = n.session_id AND s.user_id = n.user_id
JOIN bot_workspaces w ON w.user_id = s.user_id AND w.bot_id = s.bot_id
JOIN tasks t ON t.id = @task_id AND t.user_id = s.user_id AND t.assignee_bot_id = s.bot_id
JOIN task_delivery_grants g ON g.task_id = t.id AND g.user_id = t.user_id AND g.generation = t.generation
WHERE n.id = @id AND n.source_key = n.id AND n.source = 'wake' AND n.status = 'pending'
  AND s.user_id = @user_id AND s.channel_key = 'main' AND s.parent_id IS NULL AND s.abort_pending = 0
  AND w.runtime_id = @runtime_id AND t.generation = @generation AND t.status IN ('in_progress','in_review');

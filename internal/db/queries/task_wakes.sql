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
VALUES (@id, @session_id, @content, 'null', NULL, '', 'wake', 'followUp', 'pending', @created_at, '{}', (SELECT user_id FROM sessions WHERE id = @session_id))
ON CONFLICT DO NOTHING;

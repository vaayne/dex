-- name: GetUnadmittedTaskWake :one
SELECT * FROM submissions WHERE session_id = ? AND source = 'task' AND status = 'pending' AND admitted_at IS NULL;

-- name: CreateTaskWake :exec
-- A Task wake has no reply route. Its content stays mutable until admission freezes it.
INSERT INTO submissions (id, session_id, content, attachments, source_key, origin, source, status, created_at, channel_context)
VALUES (@id, @session_id, @content, 'null', @id, '', 'task', 'pending', @created_at, '{}');

-- name: UpdateUnadmittedTaskWake :exec
UPDATE submissions SET content = ? WHERE id = ? AND source = 'task' AND status = 'pending' AND admitted_at IS NULL;

-- name: FreezeTaskWake :exec
-- Native admission freezes the content. Later pointers then queue a new wake.
UPDATE submissions SET content = @content, admitted_at = @admitted_at
WHERE id = @id AND source = 'task' AND status = 'pending' AND admitted_at IS NULL;

-- name: ClearTaskWakeAssociation :exec
DELETE FROM task_inputs WHERE submission_id = ?;

-- name: CreateMainAttentionWake :execrows
-- Route Task attention to the Assignee Bot's Main session before notifying the Owner.
INSERT INTO submissions (id, session_id, content, attachments, source_key, origin, source, when_busy, status, created_at, channel_context)
VALUES (@id, @session_id, @content, 'null', NULL, '', 'wake', 'followUp', 'pending', @created_at, '{}')
ON CONFLICT DO NOTHING;

-- name: ListPendingAttentionWakes :many
SELECT id FROM submissions
WHERE session_id = @session_id AND source = 'wake' AND status = 'pending' AND id LIKE 'task-attention:%'
ORDER BY rowid;

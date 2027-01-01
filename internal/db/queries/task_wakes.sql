-- name: GetUnadmittedTaskWake :one
SELECT * FROM submissions WHERE session_id = ? AND source = 'task' AND status = 'pending' AND admitted_at IS NULL;

-- name: CreateTaskWake :exec
-- A Task wake has no reply route. Its content stays mutable until admission freezes it.
INSERT INTO submissions (id, session_id, content, attachments, source_key, origin, source, when_busy, status, created_at, channel_context)
VALUES (@id, @session_id, @content, 'null', @id, '', 'task', @when_busy, 'pending', @created_at, '{}');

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
-- Route Task attention to the Task Owner Main.
INSERT INTO submissions (id, session_id, content, attachments, source_key, origin, source, when_busy, status, created_at, channel_context)
VALUES (@id, @session_id, @content, 'null', NULL, '', 'wake', 'followUp', 'pending', @created_at, '{}')
ON CONFLICT DO NOTHING;

-- name: TaskOwnerMain :one
SELECT id FROM main_sessions
WHERE bot_id = @bot_id AND project_id IS sqlc.narg(project_id);

-- name: CanInitializeTaskMain :one
SELECT EXISTS (
    SELECT 1 FROM bots b WHERE b.id = @bot_id
      AND NOT EXISTS (SELECT 1 FROM sessions WHERE bot_id = @bot_id AND channel_key = 'main')
      AND NOT EXISTS (SELECT 1 FROM tasks WHERE owner_bot_id = @bot_id)
);

-- name: StopQueuedTaskAttention :exec
-- Never interrupt a Main turn that has already started or unrelated Main inputs.
UPDATE submissions SET status = 'unanswered', reason = 'stopped', settled_at = @now
WHERE source = 'wake' AND status = 'pending' AND admitted_at IS NULL
  AND instr(id, CAST(@prefix AS TEXT)) = 1;

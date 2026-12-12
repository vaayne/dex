-- name: GetUnadmittedTaskWake :one
SELECT * FROM submissions WHERE session_id = ? AND kind = 'task_wake' AND status = 'pending' AND admitted_at IS NULL;

-- name: CreateTaskWake :exec
INSERT INTO submissions (id, session_id, content, attachments, source_key, origin, producer, reply_channel, reply_peer, kind, status, created_at, channel_context)
VALUES (@id, @session_id, @content, 'null', @id, 'web', 'plugin', '', '', 'task_wake', 'pending', @created_at, '{}');

-- name: UpdateUnadmittedTaskWake :exec
UPDATE submissions SET content = ? WHERE id = ? AND kind = 'task_wake' AND status = 'pending' AND admitted_at IS NULL;

-- name: ClearTaskWakeAssociation :exec
DELETE FROM task_inputs WHERE submission_id = ?;

-- name: CopyTaskWakeAssociation :exec
INSERT INTO task_inputs (submission_id, task_id, generation)
SELECT @new_submission_id, i.task_id, i.generation FROM task_inputs i WHERE i.submission_id = @source_submission_id;

-- name: GetTaskMain :one
SELECT id FROM sessions WHERE bot_id = ? AND channel_key = 'main';

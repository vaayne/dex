-- name: LinkTaskObject :execrows
INSERT INTO task_objects (namespace, object_type, object_key, task_id)
SELECT @namespace, @object_type, @object_key, t.id FROM tasks t JOIN bots a ON a.id = t.assignee_bot_id
WHERE t.id = @task_id AND t.assignee_bot_id = @bot_id
ON CONFLICT (namespace, object_type, object_key) DO UPDATE SET task_id = excluded.task_id
WHERE task_objects.task_id = excluded.task_id;

-- name: ListTaskObjects :many
SELECT * FROM task_objects WHERE task_id = ? ORDER BY namespace, object_type, object_key;

-- name: HasTaskObject :one
SELECT count(*) FROM task_objects WHERE namespace = ? AND object_type = ? AND object_key = ?;

-- name: FindTaskByObject :one
SELECT t.* FROM task_objects o JOIN tasks t ON t.id = o.task_id JOIN bots a ON a.id = t.assignee_bot_id
WHERE o.namespace = ? AND o.object_type = ? AND o.object_key = ?;

-- name: TrustEvent :exec
UPDATE events SET trusted_bot_id = @trusted_bot_id WHERE id = @id;

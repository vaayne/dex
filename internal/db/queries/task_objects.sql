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

-- name: AddTaskWait :execrows
INSERT INTO task_waits (task_id, namespace, object_type, object_key, event_type, revision, after_at, alert, generation, deadline_at)
SELECT t.id, o.namespace, o.object_type, o.object_key, @event_type, @revision, @after_at, @alert, t.generation, sqlc.narg(deadline_at)
FROM task_objects o JOIN tasks t ON t.id = o.task_id JOIN bots a ON a.id = t.assignee_bot_id
WHERE t.id = @task_id AND t.assignee_bot_id = @bot_id AND t.status NOT IN ('done', 'cancelled') AND t.stopped = 0
AND o.namespace = @namespace AND o.object_type = @object_type AND o.object_key = @object_key
ON CONFLICT (task_id, namespace, object_type, object_key, event_type, revision, after_at) DO UPDATE SET alert = excluded.alert, deadline_at = excluded.deadline_at WHERE task_waits.generation = excluded.generation AND task_waits.closed_at IS NULL;

-- name: ResolveTaskWaits :many
UPDATE task_waits SET resolved_by = @event_id
WHERE task_id = @task_id AND resolved_by IS NULL AND closed_at IS NULL AND namespace = @namespace
AND object_type = @object_type AND object_key = @object_key AND event_type = @event_type
AND generation = (SELECT generation FROM tasks WHERE tasks.id = task_waits.task_id AND stopped = 0)
AND (deadline_at IS NULL OR @occurred_at <= deadline_at)
AND after_at < @occurred_at AND (task_waits.revision = '' OR task_waits.revision = sqlc.arg(event_revision))
RETURNING alert;

-- name: ListTaskWaits :many
SELECT * FROM task_waits WHERE task_id = ? ORDER BY id;

-- name: ListUnresolvedTaskWaits :many
SELECT * FROM task_waits WHERE task_id = ? AND generation = (SELECT generation FROM tasks WHERE tasks.id = task_waits.task_id)
AND resolved_by IS NULL AND closed_at IS NULL ORDER BY id;

-- name: MarkTaskGateEvent :exec
UPDATE events SET task_gate = 1 WHERE id = @id;

-- name: LatestTaskGate :one
SELECT e.* FROM events e WHERE e.namespace = @namespace AND e.event_type = @event_type AND e.task_gate = 1
AND EXISTS (SELECT 1 FROM json_each(e.objects) o WHERE o.value ->> 'type' = CAST(@object_type AS TEXT)
    AND o.value ->> 'key' = CAST(@object_key AS TEXT))
ORDER BY e.occurred_at DESC, e.id DESC LIMIT 1;

-- name: AdvanceTaskWaitHead :execrows
UPDATE task_waits SET revision = @revision, resolved_by = NULL
WHERE task_id = @task_id AND generation = @generation AND namespace = @namespace
    AND object_type = @object_type AND object_key = @object_key AND event_type = @event_type
    AND revision <> '' AND revision <> @revision AND closed_at IS NULL AND after_at < @after_at;

-- name: ResetTaskVerification :one
UPDATE tasks SET acceptance_result = '', checked_revision = '' WHERE id = @id RETURNING *;

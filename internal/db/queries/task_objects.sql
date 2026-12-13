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
AND (deadline_at IS NULL OR max(CAST(@occurred_at AS INTEGER), CAST(@received_at AS INTEGER)) <= deadline_at)
AND after_at < @occurred_at AND (task_waits.revision = '' OR task_waits.revision = sqlc.arg(event_revision))
RETURNING alert;

-- name: ListTaskWaits :many
SELECT * FROM task_waits WHERE task_id = ? ORDER BY id;

-- name: ListUnresolvedTaskWaits :many
SELECT * FROM task_waits WHERE task_id = ? AND generation = (SELECT generation FROM tasks WHERE tasks.id = task_waits.task_id)
AND resolved_by IS NULL AND (closed_at IS NULL OR after_at = -generation) ORDER BY id;

-- name: MarkTaskGateEvent :exec
UPDATE events SET trusted_bot_id = @trusted_bot_id WHERE id = @id;

-- name: ObservedTaskWaitEvidence :many
-- Find exact-revision evidence that arrived before the wait was registered.
SELECT DISTINCT e.id, e.event_type, e.occurred_at, e.received_at
FROM task_waits w JOIN events e ON e.id = (
    SELECT seen.id FROM events seen
    WHERE seen.namespace = w.namespace AND seen.event_type = w.event_type AND seen.trusted_bot_id IS NOT NULL
    AND seen.revision = w.revision AND w.after_at < seen.occurred_at
    AND (w.deadline_at IS NULL OR max(seen.occurred_at, seen.received_at) <= w.deadline_at)
    AND EXISTS (SELECT 1 FROM json_each(seen.objects) o
        WHERE o.value ->> 'type' = w.object_type AND o.value ->> 'key' = w.object_key)
    ORDER BY seen.occurred_at DESC, seen.id DESC LIMIT 1
)
WHERE w.task_id = @task_id AND w.generation = @generation AND w.namespace = @namespace
AND w.object_type = @object_type AND w.object_key = @object_key AND w.revision = @revision
AND w.closed_at IS NULL AND w.resolved_by IS NULL AND (w.deadline_at IS NULL OR w.deadline_at >= CAST(@now AS INTEGER));

-- name: FindEventMonitor :one
SELECT * FROM task_waits WHERE task_id = @task_id AND generation = @generation AND namespace = @namespace
AND object_type = @object_type AND object_key = @object_key AND event_type = @event_type AND after_at = -generation
ORDER BY id DESC LIMIT 1;

-- name: ListEventMonitors :many
SELECT sqlc.embed(w), CAST(coalesce(e.received_at, 0) AS INTEGER) AS resolved_at
FROM task_waits w JOIN tasks t ON t.id = w.task_id AND t.generation = w.generation
LEFT JOIN events e ON e.id = w.resolved_by
WHERE t.responsible_session_id = @session_id AND w.after_at = -w.generation ORDER BY w.id DESC;

-- name: StopEventMonitor :one
UPDATE task_waits SET closed_at = coalesce(closed_at, CAST(@at AS INTEGER))
WHERE task_waits.id = @id AND task_waits.after_at = -task_waits.generation AND resolved_by IS NULL AND EXISTS (
  SELECT 1 FROM tasks t WHERE t.id = task_waits.task_id AND t.generation = task_waits.generation
    AND t.responsible_session_id = @session_id AND t.stopped = 0 AND t.status = 'in_progress'
) RETURNING *;

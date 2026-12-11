-- name: ListTasksOfInput :many
-- Only a Task creation receipt gives unambiguous attribution.
SELECT task_id FROM task_inputs WHERE submission_id = @input_id
UNION
SELECT CAST(result ->> 'id' AS TEXT) AS task_id FROM task_tool_operations
WHERE source_request_id = @input_id AND action = 'new' AND result ->> 'id' IS NOT NULL;

-- name: IsDirectChildTaskTurn :one
SELECT EXISTS (SELECT 1 FROM submissions s JOIN sessions c ON c.id = s.session_id
  WHERE s.id = @turn_id AND c.parent_id = CAST(@parent_id AS INTEGER));

-- name: ListTaskHolderInputs :many
SELECT s.* FROM submissions s
JOIN sessions c ON c.id = s.session_id JOIN bots b ON b.id = c.bot_id
WHERE s.status = 'pending' AND c.archived_at IS NULL AND b.archived_at IS NULL;

-- name: ListTaskHolderProcesses :many
SELECT p.session_id, p.source_request_id FROM background_commands p
JOIN sessions c ON c.id = p.session_id JOIN bots b ON b.id = c.bot_id
WHERE p.state IN ('starting', 'running') AND p.wake <> 'none'
  AND c.archived_at IS NULL AND b.archived_at IS NULL;

-- name: ListTaskHolderMonitors :many
SELECT m.session_id, m.source_submission_id, m.root_request_id FROM monitors m
JOIN sessions c ON c.id = m.session_id JOIN bots b ON b.id = c.bot_id
WHERE m.state = 'scheduled' AND c.archived_at IS NULL AND b.archived_at IS NULL;

-- name: CountTaskHolderExternalRuns :one
SELECT count(*) FROM task_external_runs WHERE task_id = ? AND state = 'running';

-- name: GetUnattendedTaskMarker :one
SELECT * FROM task_entries
WHERE task_id = ? AND actor_kind = 'system' AND kind = 'note' AND tag = 'handoff' AND meta_json ->> 'unattended' = 1
ORDER BY seq DESC LIMIT 1;

-- name: HasTaskLedgerRearm :one
SELECT EXISTS (SELECT 1 FROM task_entries WHERE task_id = @task_id AND seq > @marker_seq
  AND (actor_kind = 'owner' OR kind = 'review' OR (kind = 'status' AND content = '')));

-- name: TaskWorkWatermarks :one
SELECT CAST(coalesce((SELECT max(rowid) FROM submissions), 0) AS INTEGER) AS submission_row,
       CAST(coalesce((SELECT max(rowid) FROM background_commands), 0) AS INTEGER) AS process_row,
       CAST(coalesce((SELECT max(rowid) FROM monitors), 0) AS INTEGER) AS monitor_row;

-- name: ListTaskWorkAfterMarker :many
SELECT id AS source_id, '' AS root_id, origin,
  CAST(parent_request_id IS NOT NULL AS INTEGER) AS delegated, 1 AS is_message
FROM submissions WHERE rowid > CAST(@submission_row AS INTEGER) AND kind = 'message'
UNION
SELECT source_request_id, '', '', 0, 0 FROM background_commands
WHERE rowid > CAST(@process_row AS INTEGER) AND wake <> 'none'
UNION
SELECT source_submission_id, root_request_id, '', 0, 0 FROM monitors
WHERE rowid > CAST(@monitor_row AS INTEGER);

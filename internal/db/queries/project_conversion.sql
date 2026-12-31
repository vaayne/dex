-- name: ConversionInventory :one
SELECT
    CAST(coalesce((SELECT s.id FROM sessions s WHERE s.bot_id = @source AND s.channel_key = 'main'), 0) AS INTEGER) AS main_id,
    (SELECT count(*) FROM sessions s WHERE s.bot_id = @source AND s.project_id IS NULL) AS sessions_to_move,
    (SELECT count(*) FROM sessions s WHERE s.bot_id = @source AND s.project_id IS NOT NULL) AS sessions_in_projects,
    (SELECT count(*) FROM tasks t WHERE t.assignee_bot_id = @source AND t.project_id IS NULL) AS tasks_to_move,
    (SELECT count(*) FROM automations a WHERE a.bot_id = @source AND a.project_id IS NULL) AS automations_to_move,
    (SELECT count(*) FROM event_subscriptions e WHERE e.bot_id = @source) AS subscriptions_owned,
    (SELECT count(*) FROM event_subscriptions e WHERE coalesce(e.notify_bot_id,e.bot_id) = @source) AS notification_targets;

-- name: GetConversion :one
SELECT * FROM project_conversions WHERE request_id = ?;

-- name: ClaimConversion :one
INSERT INTO project_conversions(request_id,source_id,preview_digest,project_name,created_at,current_preview,project_id)
VALUES (?,?,?,?,?,?,?) ON CONFLICT(source_id) DO NOTHING RETURNING *;

-- name: PendingConversions :many
SELECT * FROM project_conversions WHERE phase <> 'complete' ORDER BY created_at, request_id;

-- name: ConversionBusy :one
SELECT EXISTS (
    SELECT 1 FROM sessions s WHERE s.bot_id = @source AND
    (s.abort_pending = 1 OR EXISTS (SELECT 1 FROM submissions u WHERE u.session_id = s.id AND u.status = 'pending' AND NOT EXISTS (SELECT 1 FROM conversion_inputs i WHERE i.submission_id = u.id))
        OR EXISTS (SELECT 1 FROM main_turn_stops m WHERE m.session_id = s.id))
);

-- name: TransferExecutionProfile :execrows
UPDATE execution_profiles SET
    (name, model_provider, model_id, instructions, created_at, fallback_provider, fallback_model_id,
     context_window, thinking_level, avatar) =
    (SELECT name, model_provider, model_id, instructions, created_at, fallback_provider, fallback_model_id,
     context_window, thinking_level, avatar FROM bots WHERE bots.id = @source)
WHERE execution_profiles.id = @source;

-- name: TransferProjectMain :execrows
UPDATE sessions SET bot_id = 'coordinator', project_id = @project,
    channel_key = 'project:' || @project
WHERE id = @main AND bot_id = @source AND channel_key = 'main' AND project_id IS NULL;

-- name: RegisterProjectStorage :exec
INSERT INTO project_storage (storage_key, project_id) VALUES (?, ?);

-- name: BindConversionSessions :exec
INSERT INTO session_storage (session_id, storage_key, project_id)
SELECT id, @source AS storage_key, coalesce(project_id, @project) AS project_id FROM sessions WHERE bot_id = @source OR id = @main;

-- name: TransferProjectSessions :exec
UPDATE sessions SET bot_id = 'coordinator', project_id = coalesce(project_id, @project),
    channel_key = CASE WHEN channel_key LIKE 'chat:%' THEN 'chat:' || @source || ':' || id
        ELSE channel_key END
WHERE bot_id = @source;

-- name: TransferProjectTasks :exec
UPDATE tasks SET project_id = coalesce(project_id, @project), assignee_bot_id = 'coordinator'
WHERE assignee_bot_id = @source;

-- name: TransferProjectAutomations :exec
-- Only a binding to a moved Session follows a different Bot into this new
-- Project. Its executor and all unrelated schedules stay with that Bot.
UPDATE automations SET project_id = @project
WHERE automations.project_id IS NULL AND (automations.bot_id = @source OR
    (session = 'session' AND EXISTS (
        SELECT 1 FROM sessions s WHERE s.id = automations.target_session_id
        AND s.bot_id = automations.bot_id AND s.project_id = @project
    )));

-- name: RetireConvertedIdentity :execrows
DELETE FROM bots WHERE bots.id = @source AND bots.id NOT IN ('default', 'coordinator')
AND NOT EXISTS (SELECT 1 FROM sessions WHERE bot_id = @source)
AND EXISTS (SELECT 1 FROM project_storage r JOIN projects p ON r.project_id = p.id
    JOIN session_storage b ON b.session_id = p.main_session_id AND b.storage_key = r.storage_key
    WHERE r.storage_key = @source AND p.id = @project)
AND NOT EXISTS (SELECT 1 FROM session_storage b JOIN sessions s ON s.id = b.session_id
    WHERE b.storage_key = @source AND (s.bot_id <> 'coordinator' OR s.project_id IS NOT b.project_id
        OR (s.execution_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM exec_record_ids e
            WHERE e.id = s.execution_id AND e.bot_id = @source AND e.record_type = 'conversation'))));

-- name: FinishConversion :exec
UPDATE project_conversions SET phase = 'complete', current_preview = @preview, project_name = @name
WHERE request_id = @request;

-- name: SessionStorage :one
SELECT b.* FROM session_storage b JOIN sessions s ON s.id = b.session_id AND s.project_id = b.project_id
WHERE s.id = @session AND s.bot_id = 'coordinator';

-- name: ExecutionProfileExists :one
SELECT EXISTS(SELECT 1 FROM execution_profiles WHERE id = ?);

-- name: GetExecutionProfile :one
SELECT e.* FROM execution_profiles e JOIN project_storage p ON p.storage_key=e.id WHERE e.id = ?;

-- name: CoordinatorStorage :one
SELECT CAST(coalesce(h.runtime_key, b.storage_key, s.bot_id) AS TEXT) AS storage_key
FROM sessions s LEFT JOIN session_storage b ON b.session_id = s.id
LEFT JOIN project_runtimes h ON h.storage_key = b.storage_key AND h.project_id = b.project_id
WHERE s.bot_id = 'coordinator' AND (b.session_id IS NULL OR b.project_id = s.project_id)
AND ((@execution > 0 AND s.execution_id = @execution AND EXISTS (
    SELECT 1 FROM exec_record_ids e WHERE e.id = s.execution_id
      AND e.bot_id = coalesce(b.storage_key,s.bot_id) AND EXISTS (SELECT 1 FROM scoped_record_ids v WHERE v.id = e.id AND v.bot_id = coalesce(h.runtime_key,b.storage_key,s.bot_id)) AND e.record_type = 'conversation'))
 OR (@execution = 0 AND s.id = @session AND s.execution_id IS NULL));

-- name: BindConversionTasks :exec
INSERT INTO converted_tasks(task_id, storage_key, project_id)
SELECT id, assignee_bot_id, coalesce(project_id, @project) AS project_id FROM tasks
WHERE assignee_bot_id = @source;

-- name: BindConvertedDelivery :exec
INSERT INTO session_storage(session_id, storage_key, project_id)
SELECT s.id, t.storage_key, t.project_id FROM converted_tasks t
JOIN sessions s ON s.id = @session AND s.project_id = t.project_id AND s.bot_id = 'coordinator'
WHERE t.task_id = @task;

-- name: ConvertedTaskMain :one
SELECT p.main_session_id FROM converted_tasks t JOIN projects p ON p.id = t.project_id
WHERE t.task_id = ?;

-- name: ActiveProfileByKey :one
SELECT * FROM active_profiles WHERE id = ?;

-- name: ConvertedProject :one
SELECT p.* FROM projects p JOIN project_storage r ON p.id = r.project_id
WHERE r.storage_key = ?;

-- name: BindProjectSession :exec
INSERT INTO session_storage(session_id, storage_key, project_id)
VALUES (?, ?, ?) ON CONFLICT(session_id) DO NOTHING;

-- name: RuntimeStorage :one
SELECT CAST(coalesce((SELECT storage_key FROM project_runtimes WHERE runtime_key = @key), @key) AS TEXT);

-- name: CreateProjectRuntimes :exec
INSERT INTO project_runtimes(runtime_key,storage_key,project_id)
SELECT lower(hex(randomblob(16))), @source, p.id FROM projects p
WHERE p.id <> @project AND (EXISTS (SELECT 1 FROM session_storage b WHERE b.storage_key = @source AND b.project_id = p.id)
 OR EXISTS (SELECT 1 FROM converted_tasks t WHERE t.storage_key = @source AND t.project_id = p.id)
 OR EXISTS (SELECT 1 FROM automations a WHERE a.bot_id = @source AND a.project_id = p.id));

-- name: PartitionProjectRecords :exec
WITH RECURSIVE conversations(id, runtime_key) AS (
    SELECT s.execution_id AS id, h.runtime_key FROM sessions s JOIN session_storage b ON b.session_id = s.id
    JOIN project_runtimes h ON h.project_id = b.project_id AND h.storage_key = b.storage_key
    WHERE b.storage_key = @source AND s.execution_id IS NOT NULL
    UNION
    SELECT c.id, p.runtime_key FROM exec_conversations c JOIN conversations p ON p.id = c.owner_conversation_id
), records(id, runtime_key) AS (
    SELECT id, runtime_key FROM conversations
    UNION ALL SELECT e.id, c.runtime_key FROM exec_entries e JOIN conversations c ON c.id = e.conversation_id
    UNION ALL SELECT t.id, c.runtime_key FROM exec_tasks t JOIN conversations c ON c.id = t.conversation_id
    UNION ALL SELECT u.id, c.runtime_key FROM exec_submissions u JOIN conversations c ON c.id = u.conversation_id
    UNION ALL SELECT d.id, c.runtime_key FROM exec_documents d JOIN conversations c ON c.id = d.owner_id WHERE d.scope_kind = 'conversation'
    UNION ALL SELECT d.id, c.runtime_key FROM exec_documents d JOIN exec_tasks t ON t.id = d.owner_id
        JOIN conversations c ON c.id = t.conversation_id WHERE d.scope_kind = 'task'
)
INSERT INTO execution_scopes(record_id,runtime_key)
SELECT r.id, r.runtime_key FROM records r JOIN exec_record_ids physical ON physical.id = r.id WHERE physical.bot_id = @source;

-- name: BindCreatedTask :exec
INSERT INTO converted_tasks(task_id, storage_key, project_id) VALUES (?, ?, ?);

-- name: GetProfileSession :one
SELECT s.* FROM sessions s LEFT JOIN session_storage b ON b.session_id=s.id
LEFT JOIN project_storage p ON p.storage_key=b.storage_key AND p.project_id=b.project_id
WHERE s.channel_key=@channel AND ((s.bot_id=@profile AND s.project_id IS NULL)
 OR (s.bot_id='coordinator' AND s.project_id=p.project_id AND p.storage_key=@profile));

-- name: OwnerAutomationProfile :one
SELECT a.bot_id FROM automations a
WHERE a.id = @id AND (a.bot_id = @bot OR (@bot = 'coordinator' AND EXISTS (
 SELECT 1 FROM project_storage r WHERE r.storage_key = a.bot_id)));

-- name: ToolRuntime :one
SELECT CAST(v.bot_id AS TEXT) FROM scoped_record_ids v
JOIN exec_record_ids e ON e.id=v.id AND e.record_type='conversation'
JOIN sessions s ON s.execution_id=e.id
LEFT JOIN session_storage b ON b.session_id=s.id AND b.project_id=s.project_id
WHERE e.id=@execution AND e.bot_id=@storage AND coalesce(b.storage_key,s.bot_id)=e.bot_id;

-- name: MoveConversionDescendants :exec
WITH RECURSIVE tree(id) AS (
    SELECT id FROM sessions WHERE bot_id = @source AND project_id IS NULL
    UNION
    SELECT s.id FROM sessions s JOIN tree t ON t.id=s.parent_id OR t.id=s.forked_from
    WHERE s.project_id IS NULL
)
UPDATE sessions SET project_id = @project WHERE sessions.bot_id <> @source AND sessions.id IN (SELECT id FROM tree);

-- name: TransferSessionQuestions :exec
UPDATE questions SET bot_id='coordinator' WHERE bot_id=@source AND session_id IN
 (SELECT session_id FROM session_storage WHERE storage_key=@source);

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
VALUES (?,?,?,?,?,?,?) ON CONFLICT DO NOTHING RETURNING *;

-- name: PendingConversions :many
SELECT * FROM project_conversions WHERE phase IN ('draining','releasing') ORDER BY created_at, request_id;

-- name: ConversionBusy :one
SELECT EXISTS (
    SELECT 1 FROM sessions s WHERE s.bot_id = @source AND
    (s.abort_pending = 1 OR EXISTS (SELECT 1 FROM submissions u WHERE u.session_id = s.id AND u.status = 'pending' AND NOT EXISTS (SELECT 1 FROM conversion_inputs i WHERE i.submission_id = u.id AND EXISTS (SELECT 1 FROM project_conversions j WHERE j.request_id=i.request_id AND j.phase='draining')))
        OR EXISTS (SELECT 1 FROM main_turn_stops m WHERE m.session_id = s.id))
 UNION ALL SELECT 1 FROM conversation_owners o WHERE o.bot_id=@source AND (
 EXISTS (SELECT 1 FROM exec_tasks t INDEXED BY exec_tasks_by_conversation WHERE t.conversation_id=o.conversation_id AND t.status<>'terminal') OR
 EXISTS (SELECT 1 FROM exec_submissions u INDEXED BY exec_submissions_by_conversation WHERE u.conversation_id=o.conversation_id AND u.status IN ('queued','placed')))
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
        OR (s.execution_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM conversation_profiles e WHERE e.conversation_id = s.execution_id AND e.storage_key = @source AND e.project_id = b.project_id))));

-- name: FinishConversion :exec
UPDATE project_conversions SET phase = 'releasing', current_preview = @preview, project_name = @name
WHERE request_id = @request;

-- name: SessionStorage :one
SELECT b.* FROM session_storage b JOIN sessions s ON s.id = b.session_id AND s.project_id = b.project_id
WHERE s.id = @session AND s.bot_id = 'coordinator';

-- name: ExecutionProfileExists :one
SELECT EXISTS(SELECT 1 FROM execution_profiles e WHERE e.id = ?
AND NOT EXISTS (SELECT 1 FROM project_conversions j WHERE j.source_id=e.id AND j.phase='releasing'));

-- name: GetExecutionProfile :one
SELECT e.* FROM execution_profiles e JOIN project_storage p ON p.storage_key=e.id WHERE e.id = ?;

-- name: CoordinatorStorage :one
SELECT CAST(coalesce(h.runtime_key, b.storage_key, s.bot_id) AS TEXT) AS storage_key
FROM sessions s LEFT JOIN session_storage b ON b.session_id=s.id
LEFT JOIN project_runtimes h ON h.storage_key=b.storage_key AND h.project_id=b.project_id
WHERE s.id=@session AND s.bot_id='coordinator' AND (b.session_id IS NULL OR b.project_id=s.project_id)
AND (b.storage_key IS NULL OR h.runtime_key IS NOT NULL OR EXISTS (SELECT 1 FROM project_storage r WHERE r.storage_key=b.storage_key AND r.project_id=b.project_id))
AND NOT EXISTS (SELECT 1 FROM project_conversions j WHERE j.source_id=b.storage_key AND j.phase='releasing');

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

-- name: ConversionConversations :many
SELECT o.conversation_id, c.owner_conversation_id,
 CAST(coalesce(json_extract(c.record,'$.parent.conversationId'),0) AS INTEGER) AS parent,
 coalesce(b.project_id,'') AS project, c.id AS native_id
FROM conversation_owners o LEFT JOIN exec_conversations c ON c.id=o.conversation_id
LEFT JOIN sessions s ON s.execution_id=o.conversation_id AND s.bot_id='coordinator'
LEFT JOIN session_storage b ON b.session_id=s.id AND b.storage_key=@source
WHERE o.bot_id=@source;

-- name: TransferOwners :execrows
UPDATE conversation_owners SET bot_id='coordinator' WHERE bot_id=?;

-- name: BindConversationProfile :exec
INSERT INTO conversation_profiles(conversation_id, storage_key, project_id) VALUES (?,?,?);

-- name: StopConversion :one
UPDATE project_conversions SET phase=@phase,current_preview=coalesce(sqlc.narg(preview),current_preview)
WHERE request_id=@request AND phase='draining' RETURNING *;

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

-- name: ConversationRuntime :one
SELECT CAST(coalesce(h.runtime_key,p.storage_key,o.bot_id) AS TEXT)
 FROM conversation_owners o
 LEFT JOIN conversation_profiles p ON p.conversation_id=o.conversation_id
 LEFT JOIN project_runtimes h ON h.storage_key=p.storage_key AND h.project_id=p.project_id
 LEFT JOIN sessions s ON s.execution_id=o.conversation_id
 LEFT JOIN session_storage b ON b.session_id=s.id
 WHERE o.conversation_id=? AND o.bot_id='coordinator'
 AND (s.id IS NULL OR (s.bot_id=o.bot_id AND b.storage_key IS p.storage_key AND b.project_id IS p.project_id
 AND (b.project_id IS NULL OR b.project_id=s.project_id)))
 AND (p.storage_key IS NULL OR h.runtime_key IS NOT NULL OR EXISTS (SELECT 1 FROM project_storage r WHERE r.storage_key=p.storage_key AND r.project_id=p.project_id))
 AND NOT EXISTS (SELECT 1 FROM project_conversions j WHERE j.source_id=p.storage_key AND j.phase='releasing');

-- name: BindNewConversation :exec
INSERT INTO conversation_owners(conversation_id,bot_id,created_at)
VALUES (?,'coordinator',?);

-- name: NewConversationDomain :one
SELECT b.storage_key,b.project_id FROM sessions s
LEFT JOIN session_storage b ON b.session_id=s.id
WHERE s.id=? AND s.bot_id='coordinator' AND (b.session_id IS NULL OR b.project_id=s.project_id);

-- name: ForkConversationDomain :one
SELECT b.storage_key,b.project_id FROM conversation_owners o
LEFT JOIN conversation_profiles b ON b.conversation_id=o.conversation_id
WHERE o.conversation_id=? AND o.bot_id='coordinator';

-- name: MoveConversionDescendants :exec
WITH RECURSIVE tree(id) AS (
    SELECT id FROM sessions WHERE bot_id = @source AND project_id IS NULL
    UNION
    SELECT s.id FROM tree t CROSS JOIN sessions s INDEXED BY sessions_parent ON t.id=s.parent_id WHERE s.project_id IS NULL
    UNION SELECT s.id FROM tree t CROSS JOIN sessions s INDEXED BY sessions_fork_source ON t.id=s.forked_from
    WHERE s.project_id IS NULL
)
UPDATE sessions SET project_id = @project WHERE sessions.bot_id <> @source AND sessions.id IN (SELECT id FROM tree);

-- name: TransferSessionQuestions :exec
UPDATE questions SET bot_id='coordinator' WHERE bot_id=@source AND session_id IN
 (SELECT session_id FROM session_storage WHERE storage_key=@source);

-- name: CompleteConversion :exec
UPDATE project_conversions SET phase='complete' WHERE request_id=? AND phase='releasing';

-- name: ConvertedConversations :many
SELECT conversation_id FROM conversation_profiles WHERE storage_key=?;

-- name: ConversionBindings :many
WITH RECURSIVE tree(id) AS (
 SELECT id FROM sessions WHERE sessions.bot_id=@source AND project_id IS NULL
 UNION SELECT s.id FROM tree t CROSS JOIN sessions s INDEXED BY sessions_parent ON t.id=s.parent_id WHERE s.project_id IS NULL
    UNION SELECT s.id FROM tree t CROSS JOIN sessions s INDEXED BY sessions_fork_source ON t.id=s.forked_from WHERE s.project_id IS NULL
), bindings(value) AS (
 SELECT json_array('session',id,bot_id,channel_key,project_id,parent_id,forked_from,runner_id,cwd,model_provider,model_id,thinking_level)
 FROM sessions WHERE sessions.bot_id=@source OR id IN (SELECT id FROM tree)
 UNION ALL SELECT json_array('task',id,project_id,responsible_session_id) FROM tasks WHERE assignee_bot_id=@source
 UNION ALL SELECT json_array('automation',id,bot_id,project_id,updated_at,session,target_session_id,notification_target,runner_id,cwd,enabled)
 FROM automations WHERE automations.bot_id=@source OR target_session_id IN (SELECT id FROM tree)
 UNION ALL SELECT json_array('subscription',id,generation,bot_id,notify_bot_id,enabled) FROM event_subscriptions WHERE event_subscriptions.bot_id=@source OR notify_bot_id=@source
 UNION ALL SELECT json_array('channel',c.id,c.target_session_id,c.version,a.id) FROM channels c JOIN sessions s ON s.id=c.target_session_id
 LEFT JOIN configured_channel_addresses a ON a.channel_id=c.id WHERE s.bot_id=@source
 UNION ALL SELECT json_array('plugin',plugin_name,tool_name) FROM effective_plugin_tools WHERE effective_plugin_tools.bot_id=@source
 UNION ALL SELECT json_array('model',bot_id,slot,revision) FROM bot_tool_models WHERE bot_tool_models.bot_id IN ('',@source)
 UNION ALL SELECT json_array('mcp',bot_id,name,updated_at) FROM mcp_servers WHERE mcp_servers.bot_id IN ('',@source)
 UNION ALL SELECT json_array('vault',kind,owner,name,updated_at) FROM vault_entries WHERE (kind='agent' AND owner=@source) OR (kind='dex' AND owner='')
)
SELECT CAST(value AS TEXT) AS binding FROM bindings ORDER BY 1;

-- name: RuntimeBusy :one
-- Reload must also protect a retained profile after its Bot has gone.
WITH owned(id) AS (
    SELECT conversation_id FROM conversation_owners WHERE bot_id=@key
    UNION ALL
    SELECT p.conversation_id FROM conversation_profiles p
    WHERE p.storage_key=coalesce((SELECT storage_key FROM project_runtimes WHERE runtime_key=@key),@key)
      AND p.project_id=coalesce((SELECT project_id FROM project_runtimes WHERE runtime_key=@key),
          (SELECT project_id FROM project_storage WHERE storage_key=@key))
)
SELECT EXISTS (SELECT 1 FROM owned o WHERE EXISTS (
    SELECT 1 FROM exec_tasks t INDEXED BY exec_tasks_by_conversation
    WHERE t.conversation_id=o.id AND t.status<>'terminal'
) OR EXISTS (
    SELECT 1 FROM exec_submissions u INDEXED BY exec_submissions_by_conversation
    WHERE u.conversation_id=o.id AND u.status IN ('queued','placed')
));

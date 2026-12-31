-- name: GetSessionByExecution :one
SELECT s.* FROM sessions s LEFT JOIN session_storage b ON s.id = b.session_id
WHERE (s.bot_id = @bot_id OR (s.bot_id = 'coordinator' AND b.storage_key = @bot_id AND b.project_id = s.project_id))
AND s.execution_id = @execution_id;

-- name: GetBotSession :one
SELECT * FROM sessions
WHERE id = @session_id AND bot_id = @bot_id;

-- name: StopSessionSubmissions :execrows
UPDATE submissions SET status = 'unanswered', reason = 'stopped', settled_at = @now
WHERE session_id = @session_id AND status = 'pending';

-- name: StopSubmission :execrows
-- Stop ends one pending input that native execution withdrew.
UPDATE submissions SET status = 'unanswered', reason = 'stopped', settled_at = @now
WHERE id = @id AND status = 'pending';

-- name: HasMissingExecution :one
SELECT EXISTS (
    SELECT 1 FROM sessions s
    LEFT JOIN exec_conversations c ON c.id = s.execution_id
    LEFT JOIN exec_record_ids r ON r.id = c.id
    LEFT JOIN session_storage b ON b.session_id = s.id
    LEFT JOIN project_runtimes h ON h.storage_key = b.storage_key AND h.project_id = b.project_id
    LEFT JOIN scoped_record_ids v ON v.id = c.id
    WHERE (b.session_id IS NOT NULL AND (s.bot_id <> 'coordinator' OR b.project_id IS NOT s.project_id))
       OR (s.execution_id IS NOT NULL AND (v.bot_id IS NOT coalesce(h.runtime_key, b.storage_key, s.bot_id) OR r.bot_id IS NOT coalesce(b.storage_key, s.bot_id) OR r.record_type <> 'conversation'))
);

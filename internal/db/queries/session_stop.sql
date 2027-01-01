-- name: GetSessionByExecution :one
SELECT s.* FROM sessions s LEFT JOIN session_storage b ON s.id = b.session_id
WHERE (s.bot_id = @bot_id OR (s.bot_id = 'coordinator' AND b.storage_key = @bot_id AND (SELECT project_id FROM execution_domains WHERE id=b.project_id) IS s.project_id))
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
    LEFT JOIN conversation_owners o ON o.conversation_id = c.id
    WHERE s.execution_id IS NOT NULL AND (c.id IS NULL OR o.bot_id IS NOT s.bot_id)
);

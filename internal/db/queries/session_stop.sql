-- name: GetSessionByExecution :one
SELECT * FROM sessions WHERE bot_id = ? AND channel_key NOT LIKE 'retired-telegram:%' AND execution_id = ?;

-- name: GetSessionToStop :one
-- Stop acts on one session only. Its child sessions keep running.
SELECT * FROM sessions
WHERE id = @session_id AND bot_id = @bot_id AND channel_key NOT LIKE 'retired-telegram:%';

-- name: StopSessionSubmissions :execrows
UPDATE submissions SET status = 'unanswered', reason = 'stopped', settled_at = @now
WHERE session_id = @session_id AND status = 'pending';

-- name: StopSubmission :execrows
-- Stop ends one pending input that native execution withdrew.
UPDATE submissions SET status = 'unanswered', reason = 'stopped', settled_at = @now
WHERE id = @id AND status = 'pending';

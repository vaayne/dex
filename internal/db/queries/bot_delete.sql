-- name: LockBotWriter :exec
-- Take the SQLite writer before checking existence; this changes no rows.
UPDATE bots SET id = id WHERE 0;

-- name: BotExists :one
SELECT EXISTS (SELECT 1 FROM bots WHERE id = @bot_id);

-- name: SessionBotExists :one
SELECT EXISTS (SELECT 1 FROM sessions s JOIN bots b ON b.id = s.bot_id WHERE s.id = @session_id);

-- name: BotDeleteBusy :one
SELECT EXISTS (
    SELECT 1 FROM sessions s JOIN submissions i ON i.session_id = s.id
    WHERE s.bot_id = @bot_id AND i.status = 'pending'
    UNION ALL
    -- A Monitor that waits for its turn, a check in flight, or a command that runs.
    SELECT 1 FROM monitors m
    WHERE m.bot_id = @bot_id AND (m.running = 1 OR m.state IN ('starting', 'running'))
    UNION ALL
    SELECT 1 FROM sessions s WHERE s.bot_id = @bot_id AND s.abort_pending = 1
    UNION ALL
    SELECT 1 FROM sessions s JOIN main_turn_stops stop ON stop.session_id = s.id WHERE s.bot_id = @bot_id
    UNION ALL
    SELECT 1 FROM sessions parent JOIN sessions child ON child.parent_id = parent.id
    WHERE parent.bot_id = @bot_id AND child.bot_id <> @bot_id AND (
        EXISTS (SELECT 1 FROM submissions i WHERE i.session_id = child.id AND i.status = 'pending')
    )
    UNION ALL
    -- A frozen Task wake is an exact replay receipt, even before native admission completes.
    SELECT 1 FROM submissions i JOIN sessions s ON s.id = i.session_id
    JOIN tasks t ON t.assignee_bot_id = @bot_id
    WHERE s.bot_id <> @bot_id AND i.source = 'task' AND i.status = 'pending' AND i.admitted_at IS NOT NULL AND (EXISTS (
        SELECT 1 FROM task_inputs ti WHERE ti.submission_id = i.id AND ti.task_id = t.id
    ) OR EXISTS (
        SELECT 1 FROM json_each(i.content, '$.items') WHERE value ->> 'taskKey' = 'T-' || t.number
    ))
);

-- name: ListBotDeletions :many
SELECT * FROM bot_deletions ORDER BY created_at, bot_id;

-- name: FinishBotDeletion :exec
DELETE FROM bot_deletions WHERE bot_id = ?;

-- name: SetBotDeletionError :exec
UPDATE bot_deletions SET last_error = @last_error WHERE bot_id = @bot_id;

-- name: ListUnknownBotProcesses :many
SELECT id, label, pid, cwd, process_started_at FROM monitors
WHERE bot_id = @bot_id AND kind = 'command' AND state = 'unknown'
ORDER BY id;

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
    SELECT 1 FROM project_conversions WHERE source_id = @bot_id AND phase IN ('draining','releasing')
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
);

-- name: BotWorkDependencies :many
SELECT CAST('T-' || number AS TEXT) AS resource FROM tasks WHERE assignee_bot_id = @bot_id OR owner_bot_id = @bot_id
UNION ALL
SELECT 'Automation ' || name || ' (' || id || ')' FROM automations WHERE bot_id = @bot_id;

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

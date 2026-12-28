-- name: ListConfiguredChannelAddresses :many
SELECT CAST(id AS TEXT) AS id, CAST(bot_id AS TEXT) AS bot_id,
       CAST(platform AS TEXT) AS platform, CAST(account_id AS TEXT) AS account_id,
       CAST(peer AS TEXT) AS peer
FROM configured_channel_addresses
WHERE bot_id = ?
ORDER BY platform, peer, id;

-- name: GetConfiguredChannelAddress :one
SELECT CAST(id AS TEXT) AS id, CAST(bot_id AS TEXT) AS bot_id,
       CAST(platform AS TEXT) AS platform, CAST(account_id AS TEXT) AS account_id,
       CAST(peer AS TEXT) AS peer
FROM configured_channel_addresses
WHERE id = ? AND bot_id = ?;

-- name: GetPrimaryNotificationTarget :one
SELECT CAST(a.id AS TEXT) AS id, CAST(a.bot_id AS TEXT) AS bot_id,
       CAST(a.platform AS TEXT) AS platform, CAST(a.account_id AS TEXT) AS account_id,
       CAST(a.peer AS TEXT) AS peer
FROM bots b
JOIN configured_channel_addresses a ON a.id = b.primary_notification_target AND a.bot_id = b.id
WHERE b.id = ?;

-- name: SetPrimaryNotificationTarget :execrows
UPDATE bots SET primary_notification_target = ? WHERE id = ?;

-- name: GetAutomationOutboxInfo :one
-- The run ID is the ID of its submission, which keeps the final answer of the run.
SELECT a.name, a.bot_id, CAST(b.account_id AS TEXT) AS account_id, CAST(b.peer AS TEXT) AS peer,
    CAST(COALESCE(s.answer, '') AS TEXT) AS answer
FROM automation_runs r
JOIN automations a ON a.id = r.automation_id
JOIN bots bot ON bot.id = a.bot_id
JOIN configured_channel_addresses b ON b.bot_id = a.bot_id AND b.id =
    CASE a.notification_route WHEN 'default' THEN bot.primary_notification_target WHEN 'target' THEN a.notification_target END
LEFT JOIN submissions s ON s.id = r.id
WHERE r.id = ?;

-- name: GetAutomationOutboxSession :one
-- An owner for the Outbox FK only. This is not a source input or delivery route.
SELECT id FROM sessions
WHERE bot_id = ? AND parent_id IS NULL
ORDER BY (channel_key = 'main') DESC, id
LIMIT 1;

-- name: WorkspaceNotificationTarget :one
SELECT primary_notification_target FROM bot_workspaces WHERE runtime_id = ?;

-- name: SetWorkspaceNotificationTarget :exec
UPDATE bot_workspaces SET primary_notification_target = ? WHERE runtime_id = ?;

-- name: ChannelPaired :one
SELECT EXISTS (SELECT 1 FROM configured_channel_addresses
WHERE bot_id = @bot_id AND peer = @peer AND account_id = @account_id);

-- name: ListPairedChannel :many
SELECT CAST(peer AS TEXT) AS peer, account_id FROM configured_channel_addresses
WHERE bot_id = @bot_id AND platform = @platform ORDER BY peer;

-- name: CanSendOutbox :one
SELECT EXISTS (SELECT 1 FROM outbox_messages WHERE id = ? AND status = 'pending');

-- name: GetLatestChannelIngress :one
-- Compare just the newest direct message and completed command. A message
-- wins a timestamp tie. Return a revoked winner too: never use an older peer.
WITH message AS (
    SELECT s.origin AS peer,
           s.channel_context, s.channel_revoked, s.received_at
    FROM submissions s JOIN sessions c ON c.id = s.session_id
    WHERE ((c.bot_id = @bot_id AND c.project_id IS NULL AND CAST(@project AS TEXT) = '') OR (c.project_id = @project AND c.channel_key = 'project:' || @project)) AND s.source = 'user' AND s.origin LIKE '%:%'
    ORDER BY s.received_at DESC, s.rowid DESC LIMIT 1
), command AS (
    SELECT peer, channel_context, received_at FROM channel_commands
    WHERE bot_id = @bot_id AND coalesce(channel_context ->> 'targetId',0)=0 AND CAST(@project AS TEXT) = '' AND completed = 1 AND received_at > 0
    ORDER BY received_at DESC, rowid DESC LIMIT 1
), candidates AS (
    SELECT peer, channel_context, channel_revoked, received_at, 1 AS direct FROM message
    UNION ALL
    SELECT peer, channel_context, 0, received_at, 0 FROM command
)
SELECT peer, channel_context, channel_revoked FROM candidates
ORDER BY received_at DESC, direct DESC LIMIT 1;

-- name: GetChannelTarget :one
SELECT * FROM channel_targets WHERE bot_id = ? AND platform = ?;

-- name: ListChannelTargets :many
SELECT * FROM channel_targets WHERE bot_id = ?;

-- name: SetChannelTarget :exec
INSERT OR REPLACE INTO channel_targets (bot_id, platform, project_id, version, changed_at)
SELECT @bot_id, @platform, sqlc.narg(project_id), coalesce(t.version, 0) + 1, CAST(unixepoch('subsec') * 1000 AS INTEGER)
FROM (SELECT 1) seed LEFT JOIN channel_targets t ON t.bot_id = @bot_id AND t.platform = @platform
WHERE t.project_id IS NOT sqlc.narg(project_id);

-- name: ScopedChannelAddresses :many
SELECT CAST(a.bot_id AS TEXT) AS owner_id, CAST(a.peer AS TEXT) AS peer,
       CAST(a.account_id AS TEXT) AS account_id, CAST(coalesce(t.version,0) AS INTEGER) AS version
FROM configured_channel_addresses a JOIN bots b ON b.id = a.bot_id
LEFT JOIN channel_targets t ON t.bot_id = a.bot_id AND t.platform = a.platform
WHERE ((t.project_id IS NULL AND a.bot_id = @bot_id AND CAST(@project AS TEXT) = '')
    OR t.project_id = CAST(@project AS TEXT))
AND ((CAST(@destination AS TEXT) = '' AND a.id = b.primary_notification_target)
    OR a.platform = @destination OR a.peer = @destination);

-- name: PinChannelReceipt :one
INSERT INTO channel_receipts(source_hash, bot_id, platform, version)
VALUES(dex_channel_source_hash(CAST(@source_key AS TEXT)),@bot_id,@platform,coalesce((SELECT version FROM channel_targets WHERE bot_id=@bot_id AND platform=@platform),0))
ON CONFLICT(source_hash) DO UPDATE SET version=channel_receipts.version
RETURNING *;

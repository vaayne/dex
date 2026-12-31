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
    FROM submissions s
    WHERE s.session_id = @main_id AND s.source = 'user' AND s.origin LIKE '%:%'
    ORDER BY s.received_at DESC, s.rowid DESC LIMIT 1
), command AS (
    SELECT peer, channel_context, received_at FROM channel_commands c
    WHERE coalesce(channel_context ->> 'targetId',
          (SELECT x.id FROM sessions x WHERE x.bot_id = c.bot_id AND x.channel_key = 'main' AND c.bot_id=@bot_id), 0) = @main_id AND completed = 1 AND received_at > 0
    ORDER BY received_at DESC, rowid DESC LIMIT 1
), candidates AS (
    SELECT peer, channel_context, channel_revoked, received_at, 1 AS direct FROM message
    UNION ALL
    SELECT peer, channel_context, 0, received_at, 0 FROM command
)
SELECT peer, channel_context, channel_revoked FROM candidates
ORDER BY received_at DESC, direct DESC LIMIT 1;


-- name: GetChannelTarget :one
SELECT t.target_session_id, t.version, t.changed_at, coalesce(m.bot_id,'') AS target_bot,
       CAST(m.project_id IS NOT NULL AS INTEGER) AS is_project,
       CAST(m.id IS NOT NULL AS INTEGER) AS valid
FROM channels t LEFT JOIN main_sessions m ON m.id=t.target_session_id
WHERE t.address=@address AND t.platform=@platform;

-- name: GetChannel :one
SELECT * FROM channels WHERE id=?;

-- name: GetSetupChannel :one
SELECT * FROM channels WHERE platform=@platform AND id GLOB CAST(@main_id AS INTEGER) || '.*';

-- name: CreateSetupChannel :one
-- The prefix identifies the setup page only. The random part prevents reuse
-- of a deleted Channel ID when the same page connects another account.
INSERT INTO channels(id,platform,address,target_session_id)
SELECT m.id || '.' || lower(hex(randomblob(16))), @platform,
       CASE WHEN EXISTS (SELECT 1 FROM channels WHERE platform=@platform AND address=m.bot_id)
            THEN 'channel.' || lower(hex(randomblob(16))) ELSE m.bot_id END, m.id
FROM main_sessions m WHERE m.id=@main_id AND m.project_id IS NULL
RETURNING *;

-- name: ListChannels :many
SELECT c.*, CAST(coalesce(a.account_id,'') AS TEXT) AS account_id
FROM channels c LEFT JOIN channel_accounts a ON a.platform=c.platform AND a.address=c.address
ORDER BY c.id;

-- name: ListBotChannels :many
SELECT c.address, c.platform, CAST(coalesce(a.account_id,'') AS TEXT) AS account_id
FROM channel_destinations c LEFT JOIN channel_accounts a ON a.platform=c.platform AND a.address=c.address
WHERE c.bot_id=? AND c.project_id IS NULL;

-- name: SetChannelTarget :execrows
UPDATE channels SET target_session_id=@target_session_id, version=version+1, changed_at=CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE channels.id=@id AND channels.version=@version AND target_session_id<>@target_session_id
 AND EXISTS (SELECT 1 FROM main_sessions m WHERE m.id=@target_session_id);

-- name: ScopedChannelAddresses :many
SELECT CAST(c.address AS TEXT) AS owner_id, CAST(a.peer AS TEXT) AS peer,
       CAST(a.account_id AS TEXT) AS account_id, CAST(c.version AS INTEGER) AS version
FROM configured_channel_addresses a JOIN channel_destinations c ON c.address=a.bot_id AND c.platform=a.platform
JOIN bots b ON b.id=c.bot_id
WHERE c.target_session_id = @main_id
AND ((CAST(@destination AS TEXT) = '' AND a.id = b.primary_notification_target)
    OR a.platform = @destination OR a.peer = @destination);

-- name: PinChannelReceipt :one
INSERT INTO channel_receipts(source_hash, bot_id, platform, version)
VALUES(dex_channel_source_hash(CAST(@source_key AS TEXT)),@bot_id,@platform,coalesce((SELECT version FROM channels WHERE address=@bot_id AND platform=@platform),0))
ON CONFLICT(source_hash) DO UPDATE SET version=channel_receipts.version
RETURNING *;

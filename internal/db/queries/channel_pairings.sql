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
    SELECT CAST(s.reply_channel || ':' || s.reply_peer AS TEXT) AS peer,
           s.channel_context, s.channel_revoked, s.received_at
    FROM submissions s JOIN sessions c ON c.id = s.session_id
    WHERE c.bot_id = @bot_id AND s.producer = 'user' AND s.kind = 'message'
      AND s.reply_channel <> '' AND s.reply_peer <> ''
    ORDER BY s.received_at DESC, s.rowid DESC LIMIT 1
), command AS (
    SELECT peer, channel_context, received_at FROM channel_commands
    WHERE bot_id = @bot_id AND completed = 1 AND received_at > 0
    ORDER BY received_at DESC, rowid DESC LIMIT 1
), candidates AS (
    SELECT peer, channel_context, channel_revoked, received_at, 1 AS direct FROM message
    UNION ALL
    SELECT peer, channel_context, 0, received_at, 0 FROM command
)
SELECT peer, channel_context, channel_revoked FROM candidates
ORDER BY received_at DESC, direct DESC LIMIT 1;

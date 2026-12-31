-- name: ChannelWebhookID :one
-- Paths already registered at a provider are independent of future Bot IDs.
SELECT CAST(coalesce((SELECT channel_id FROM channel_webhook_paths
    WHERE platform = @platform AND path = @path), @path) AS TEXT) AS channel_id;

-- name: EnqueueChannelWebhook :exec
INSERT INTO channel_webhook_queue (platform, account, event_id, channel_id, received_at, payload)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (platform, account, event_id) DO NOTHING;

-- name: NextChannelWebhook :one
SELECT id, payload, received_at FROM channel_webhook_queue
WHERE channel_id = ? AND platform = ? AND account = ? AND payload IS NOT NULL
ORDER BY id LIMIT 1;

-- name: FinishChannelWebhook :exec
UPDATE channel_webhook_queue SET payload = NULL WHERE id = ?;

-- name: CountHandledChannelWebhook :one
SELECT count(*) FROM channel_webhook_queue
WHERE platform = ? AND account = ? AND event_id = ? AND payload IS NULL;

-- name: PruneHandledChannelWebhooks :exec
DELETE FROM channel_webhook_queue WHERE payload IS NULL AND received_at < ?;

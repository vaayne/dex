-- name: GetWechatSettings :one
SELECT * FROM wechat_settings WHERE channel_id = ?;

-- name: SetWechatSettings :exec
INSERT INTO wechat_settings (channel_id, token, base_url, wechat_bot_id, owner) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (channel_id) DO UPDATE SET token = excluded.token, base_url = excluded.base_url,
wechat_bot_id = excluded.wechat_bot_id, owner = excluded.owner;

-- name: DeleteWechatSettings :exec
DELETE FROM wechat_settings WHERE channel_id = ?;

-- name: EnsureWechatRuntime :one
INSERT INTO wechat_runtime (channel_id, owner) VALUES (?, ?)
ON CONFLICT (channel_id, owner) DO UPDATE SET channel_id = excluded.channel_id RETURNING *;

-- name: GetWechatRuntime :one
SELECT * FROM wechat_runtime WHERE channel_id = ? AND owner = ?;

-- name: SetWechatCursor :exec
UPDATE wechat_runtime SET cursor = ? WHERE channel_id = ? AND owner = ?;

-- name: SetWechatContext :exec
UPDATE wechat_runtime SET context_token = @context_token, context_message_id = @message_id
WHERE channel_id = @channel_id AND owner = @owner AND context_message_id <= @message_id;

-- name: SetWechatPause :exec
UPDATE wechat_runtime SET pause_until = ? WHERE channel_id = ? AND owner = ?;

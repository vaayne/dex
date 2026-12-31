-- name: SetTelegramRetryAt :exec
UPDATE telegram_settings SET retry_at = max(retry_at, @retry_at)
WHERE channel_id = @channel_id AND token = @token;

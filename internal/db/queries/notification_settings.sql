-- name: GetQuietHours :one
SELECT quiet_hours_start, quiet_hours_end, quiet_hours_timezone FROM notification_settings WHERE id = 1;

-- name: SetQuietHours :exec
UPDATE notification_settings
SET quiet_hours_start = ?, quiet_hours_end = ?, quiet_hours_timezone = ?
WHERE id = 1;

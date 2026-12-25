-- name: GetSystemSettings :one
SELECT id, update_channel FROM system_settings WHERE id = 1;

-- name: SetUpdateChannel :exec
INSERT INTO system_settings (id, update_channel)
VALUES (1, ?)
ON CONFLICT(id) DO UPDATE SET update_channel = excluded.update_channel;

-- name: GetContextWindow :one
SELECT context_window FROM system_settings WHERE id = 1;

-- name: SetContextWindow :exec
UPDATE system_settings SET context_window = ? WHERE id = 1;

-- name: EffectiveContextWindow :one
SELECT CAST(coalesce(bots.context_window, system_settings.context_window, 0) AS INTEGER)
FROM bots CROSS JOIN system_settings WHERE bots.id = ? AND system_settings.id = 1;

-- name: GetProviderGroups :one
SELECT provider_groups FROM system_settings WHERE id = 1;

-- name: SetProviderGroups :exec
UPDATE system_settings SET provider_groups = ? WHERE id = 1;

-- name: GetPreviewSettings :one
SELECT preview_domain, preview_console FROM system_settings WHERE id = 1;

-- name: SetPreviewSettings :exec
UPDATE system_settings SET preview_domain = ?, preview_console = ? WHERE id = 1;

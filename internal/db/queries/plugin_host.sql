-- name: ListInstalledPlugins :many
SELECT name, digest, manifest, enabled, config, generation FROM plugins ORDER BY name;

-- name: GetInstalledPlugin :one
SELECT name, digest, manifest, enabled, config, generation FROM plugins WHERE name = ?;

-- name: GetPluginPackage :one
SELECT package FROM plugins WHERE name = ? AND digest = ?;

-- name: SavePluginPackage :exec
INSERT INTO plugins (name, package, digest, manifest) VALUES (?, ?, ?, ?)
ON CONFLICT (name) DO UPDATE SET package = excluded.package, digest = excluded.digest,
  manifest = excluded.manifest, generation = plugins.generation + 1;

-- name: SetPluginEnabled :execrows
UPDATE plugins SET enabled = ?, generation = generation + 1 WHERE name = ?;

-- name: SetPluginConfig :execrows
UPDATE plugins SET config = ?, generation = generation + 1 WHERE name = ?;

-- name: DeleteInstalledPlugin :execrows
DELETE FROM plugins WHERE name = ?;

-- name: ListPluginSources :many
SELECT * FROM plugin_sources WHERE plugin_name = ? ORDER BY name, id;

-- name: GetPluginSource :one
SELECT * FROM plugin_sources WHERE plugin_name = ? AND id = ?;

-- name: GetSourceState :one
SELECT sqlc.embed(plugin_sources), plugins.manifest, plugins.config AS plugin_config,
  plugins.digest, plugins.generation AS plugin_generation
FROM plugin_sources JOIN plugins ON plugins.name = plugin_sources.plugin_name
WHERE plugin_sources.id = ? AND plugin_sources.enabled = 1 AND plugins.enabled = 1;

-- name: CreatePluginSource :one
INSERT INTO plugin_sources (id, plugin_name, name, enabled, config, task_bot_id, hold_unmatched)
VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: UpdatePluginSource :one
UPDATE plugin_sources SET name = ?, enabled = ?, config = ?, task_bot_id = ?, hold_unmatched = ?,
  generation = generation + 1 WHERE plugin_name = ? AND id = ? RETURNING *;

-- name: BumpAllPluginSources :exec
UPDATE plugin_sources SET generation = generation + 1 WHERE plugin_name = ?;

-- name: BumpPluginSource :exec
UPDATE plugin_sources SET generation = generation + 1 WHERE plugin_name = ? AND id = ?;

-- name: DeletePluginSource :execrows
DELETE FROM plugin_sources WHERE plugin_name = ? AND id = ?;

-- name: FinishPluginDelivery :execrows
UPDATE plugin_sources SET last_run = ?, last_error = ?
WHERE plugin_sources.id = ? AND plugin_sources.generation = sqlc.arg(source_generation) AND plugin_sources.enabled = 1
  AND EXISTS (SELECT 1 FROM plugins WHERE plugins.name = plugin_sources.plugin_name
    AND plugins.generation = sqlc.arg(plugin_generation) AND plugins.enabled = 1);

-- name: ListPollSources :many
SELECT plugin_sources.id FROM plugin_sources JOIN plugins ON plugins.name = plugin_sources.plugin_name
WHERE plugin_sources.enabled = 1 AND plugins.enabled = 1 AND json_type(plugins.manifest, '$.trigger.poll') IS NOT NULL
ORDER BY plugin_sources.id;

-- name: ClaimPluginPoll :execrows
UPDATE plugin_sources SET polled_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND generation = sqlc.arg(generation) AND (polled_at IS NULL OR polled_at <= sqlc.arg(due_before));

-- name: FinishPluginPoll :execrows
UPDATE plugin_sources SET poll_cursor = ?, last_run = ?, last_error = ''
WHERE plugin_sources.id = ? AND plugin_sources.generation = sqlc.arg(source_generation) AND plugin_sources.enabled = 1
  AND EXISTS (SELECT 1 FROM plugins WHERE plugins.name = plugin_sources.plugin_name
    AND plugins.generation = sqlc.arg(plugin_generation) AND plugins.enabled = 1);

-- name: ListBotPlugins :many
SELECT plugin_name FROM bot_plugins WHERE bot_id = ? ORDER BY plugin_name;

-- name: ClearBotPlugins :exec
DELETE FROM bot_plugins WHERE bot_id = ?;

-- name: AddBotPlugin :exec
INSERT INTO bot_plugins (bot_id, plugin_name) VALUES (?, ?);

-- name: ListPluginBots :many
SELECT bot_id FROM bot_plugins WHERE plugin_name = ? ORDER BY bot_id;

-- name: GetPluginToolState :one
-- The current state of a plugin tool call. A missing row means the Bot did not select an enabled plugin.
SELECT plugins.digest, plugins.generation FROM bot_plugins JOIN plugins ON plugins.name = bot_plugins.plugin_name
WHERE bot_plugins.bot_id = ? AND bot_plugins.plugin_name = ? AND plugins.enabled = 1;

-- name: ListBotToolPlugins :many
SELECT plugins.name, plugins.digest, plugins.manifest FROM bot_plugins JOIN plugins ON plugins.name = bot_plugins.plugin_name
WHERE bot_plugins.bot_id = ? AND plugins.enabled = 1 ORDER BY plugins.name;

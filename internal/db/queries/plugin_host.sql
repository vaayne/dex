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

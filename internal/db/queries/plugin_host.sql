-- name: ListInstalledPlugins :many
SELECT name, digest, manifest, enabled, config, generation, hook_cursor, hook_failures, hook_error FROM plugins ORDER BY name;

-- name: GetInstalledPlugin :one
SELECT name, digest, manifest, enabled, config, generation, hook_cursor, hook_failures, hook_error FROM plugins WHERE name = ?;

-- name: GetPluginPackage :one
SELECT package FROM plugins WHERE name = ? AND digest = ?;

-- name: SavePluginPackage :exec
-- A new install is disabled, so its Hook has not started. An update gives the Hook new attempts and
-- keeps its place. An update without the Hook ends it. An update that adds the Hook starts a new
-- Hook after the newest Task change, or at the next enable of a disabled plugin.
INSERT INTO plugins (name, package, digest, manifest) VALUES (sqlc.arg(name), sqlc.arg(package), sqlc.arg(digest), sqlc.arg(manifest))
ON CONFLICT (name) DO UPDATE SET package = excluded.package, digest = excluded.digest,
  manifest = excluded.manifest, generation = plugins.generation + 1, hook_failures = 0, hook_error = '',
  hook_cursor = CASE
    WHEN NOT EXISTS (SELECT 1 FROM json_each(excluded.manifest, '$.hooks') WHERE value = 'task.changed') THEN NULL
    WHEN EXISTS (SELECT 1 FROM json_each(plugins.manifest, '$.hooks') WHERE value = 'task.changed') THEN plugins.hook_cursor
    WHEN plugins.enabled = 1 THEN (SELECT coalesce(max(id), 0) FROM task_entries)
  END;

-- name: SetPluginEnabled :execrows
-- The first enable starts the Hook after the newest Task change. A disable pauses the Hook, and a
-- later enable continues from its place, so the Hook gets the changes from the pause.
UPDATE plugins SET enabled = sqlc.arg(enabled), generation = generation + 1,
  hook_cursor = CASE WHEN sqlc.arg(enabled) = 1 AND hook_cursor IS NULL
    AND EXISTS (SELECT 1 FROM json_each(plugins.manifest, '$.hooks') WHERE value = 'task.changed')
    THEN (SELECT coalesce(max(id), 0) FROM task_entries) ELSE hook_cursor END
WHERE name = sqlc.arg(name);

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

-- name: ListHookPlugins :many
SELECT name, digest, config, generation, hook_cursor, hook_failures, hook_error FROM plugins
WHERE enabled = 1 AND hook_cursor IS NOT NULL AND EXISTS (SELECT 1 FROM json_each(plugins.manifest, '$.hooks') WHERE value = 'task.changed')
ORDER BY name;

-- name: NextHookEntry :one
-- task_entries is append-only and SQLite has one writer, so the ID order is the commit order.
SELECT sqlc.embed(task_entries), tasks.number AS task_number, tasks.title AS task_title,
  tasks.status AS task_status, tasks.assignee_bot_id AS task_assignee_bot_id
FROM task_entries JOIN tasks ON tasks.id = task_entries.task_id
WHERE task_entries.id > ? ORDER BY task_entries.id LIMIT 1;

-- name: FinishHook :execrows
-- A change of the package, config, or enabled state after the call discards its result.
UPDATE plugins SET hook_cursor = sqlc.arg(cursor), hook_failures = sqlc.arg(failures), hook_error = sqlc.arg(error)
WHERE name = sqlc.arg(name) AND generation = sqlc.arg(generation) AND enabled = 1
  AND hook_cursor = sqlc.arg(prev_cursor) AND hook_failures = sqlc.arg(prev_failures);

-- name: ListToolPolicies :many
-- The enabled toolBefore policies that decide calls of the tool, in name order.
SELECT name, package, digest, config FROM plugins
WHERE enabled = 1 AND EXISTS (SELECT 1 FROM json_each(plugins.manifest, '$.hooks') WHERE value = 'toolBefore')
  AND EXISTS (SELECT 1 FROM json_each(plugins.manifest, '$.toolBefore.tools') WHERE value = CAST(sqlc.arg(tool) AS TEXT))
ORDER BY name;

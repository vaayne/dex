-- name: ListInstalledPlugins :many
SELECT name, digest, manifest, sources_enabled, tools_enabled, tools_config, generation
FROM plugins ORDER BY name;

-- name: GetInstalledPlugin :one
SELECT name, digest, manifest, sources_enabled, tools_enabled, tools_config, generation
FROM plugins WHERE name = ?;

-- name: GetPluginPackage :one
SELECT script FROM plugins WHERE name = ? AND digest = ?;

-- name: SavePluginPackage :exec
-- Pass the module states after comparing the new package permissions with the old ones.
INSERT INTO plugins (name, package, digest, manifest, sources_enabled, tools_enabled, script)
VALUES (@name, @package, @digest, @manifest, @sources_enabled, @tools_enabled, @script)
ON CONFLICT (name) DO UPDATE SET package = excluded.package, digest = excluded.digest,
    manifest = excluded.manifest, script = excluded.script, sources_enabled = excluded.sources_enabled,
    tools_enabled = excluded.tools_enabled;

-- name: SetPluginSourcesEnabled :execrows
UPDATE plugins SET sources_enabled = @enabled, generation = generation + 1 WHERE name = @name;

-- name: SetPluginToolsEnabled :execrows
UPDATE plugins SET tools_enabled = @enabled, generation = generation + 1 WHERE name = @name;

-- name: SetPluginToolsConfig :execrows
UPDATE plugins SET tools_config = @config, generation = generation + 1 WHERE name = @name;

-- name: DeleteInstalledPlugin :execrows
DELETE FROM plugins WHERE name = ?;

-- name: ListSources :many
SELECT * FROM sources ORDER BY plugin_name, name, id;

-- name: ListPluginSources :many
SELECT * FROM sources WHERE plugin_name = ? ORDER BY name, id;

-- name: GetSource :one
SELECT * FROM sources WHERE id = ?;

-- name: GetSourceState :one
SELECT sqlc.embed(sources), plugins.manifest, plugins.digest, plugins.generation AS plugin_generation
FROM sources JOIN plugins ON plugins.name = sources.plugin_name
WHERE sources.id = ? AND sources.enabled = 1 AND plugins.sources_enabled = 1;

-- name: CreateSource :one
INSERT INTO sources (id, plugin_name, name, enabled, config, bot_id, mode, interval_seconds)
VALUES (@id, @plugin_name, @name, @enabled, @config, @bot_id, @mode, @interval_seconds) RETURNING *;

-- name: UpdateSource :one
UPDATE sources SET name = @name, enabled = @enabled, config = @config,
    mode = @mode, interval_seconds = @interval_seconds, generation = generation + 1
WHERE id = @id AND bot_id = @bot_id RETURNING *;

-- name: GetSourceEventSession :one
-- The stable channel key also locates the read-only Session after source deletion.
SELECT * FROM sessions WHERE channel_key GLOB 'event:*'
  AND channel_key = 'event:' || CAST(@source_id AS TEXT);

-- name: SetSourcePreferences :execrows
UPDATE sources SET preferences = @preferences WHERE id = @id;

-- name: BumpPluginSource :exec
UPDATE sources SET generation = generation + 1 WHERE id = @id;

-- name: DeleteSource :execrows
DELETE FROM sources WHERE id = ?;

-- name: FinishPluginDelivery :execrows
UPDATE sources SET last_run = @last_run, last_error = @last_error
WHERE sources.id = @id AND sources.generation = sqlc.arg(source_generation) AND sources.enabled = 1
  AND EXISTS (SELECT 1 FROM plugins WHERE plugins.name = sources.plugin_name
    AND plugins.generation = sqlc.arg(plugin_generation) AND plugins.sources_enabled = 1);

-- name: ListPollSources :many
SELECT sources.id FROM sources JOIN plugins ON plugins.name = sources.plugin_name
WHERE sources.enabled = 1 AND plugins.sources_enabled = 1
  AND json_type(plugins.manifest, '$.sources.poll') = 'object'
ORDER BY sources.id;

-- name: ClaimPluginPoll :execrows
UPDATE sources SET polled_at = @now
WHERE sources.id = @id AND sources.generation = sqlc.arg(source_generation) AND sources.enabled = 1
  AND (polled_at IS NULL OR polled_at <= CAST(@due_before AS INTEGER))
  AND EXISTS (SELECT 1 FROM plugins WHERE plugins.name = sources.plugin_name
    AND plugins.generation = sqlc.arg(plugin_generation) AND plugins.sources_enabled = 1);

-- name: FinishPluginPoll :execrows
UPDATE sources SET poll_cursor = @poll_cursor, last_run = @last_run, last_error = ''
WHERE sources.id = @id AND sources.generation = sqlc.arg(source_generation) AND sources.enabled = 1
  AND EXISTS (SELECT 1 FROM plugins WHERE plugins.name = sources.plugin_name
    AND plugins.generation = sqlc.arg(plugin_generation) AND plugins.sources_enabled = 1);

-- name: ListBotPluginTools :many
SELECT plugin_name, tool_name FROM bot_plugin_tools WHERE bot_id = ? ORDER BY plugin_name, tool_name;

-- name: AddBotPluginTool :exec
INSERT INTO bot_plugin_tools (bot_id, plugin_name, tool_name, grant_token) VALUES (?, ?, ?, lower(hex(randomblob(16))));

-- name: ListPluginToolGrants :many
SELECT bot_id, tool_name FROM bot_plugin_tools WHERE plugin_name = ? ORDER BY bot_id, tool_name;

-- name: DeletePluginToolGrant :execrows
DELETE FROM bot_plugin_tools WHERE plugin_name = @plugin_name AND tool_name = @tool_name AND bot_id = @bot_id;

-- name: GetPluginToolState :one
SELECT p.digest, p.generation, p.manifest, p.tools_config, g.grant_token
FROM bot_plugin_tools g JOIN plugins p ON p.name = g.plugin_name
WHERE g.bot_id = @bot_id AND g.plugin_name = @plugin_name AND g.tool_name = @tool_name AND p.tools_enabled = 1;

-- name: ListBotToolPlugins :many
SELECT p.name, p.digest, p.manifest, p.generation, g.tool_name, g.grant_token
FROM bot_plugin_tools g JOIN plugins p ON p.name = g.plugin_name
WHERE g.bot_id = ? AND p.tools_enabled = 1 ORDER BY p.name, g.tool_name;

-- name: ListLegacyPluginPackages :many
SELECT name, package, digest, manifest FROM plugins WHERE script IS NULL ORDER BY name;

-- name: SaveLegacyPluginScript :exec
UPDATE plugins SET script = @script, manifest = @manifest, digest = @digest WHERE name = @name;

-- name: ListPluginDrafts :many
SELECT state FROM plugin_drafts ORDER BY name;

-- name: GetPluginDraft :one
SELECT state FROM plugin_drafts WHERE name = ?;

-- name: SavePluginDraft :exec
INSERT INTO plugin_drafts (name, state) VALUES (?, ?)
ON CONFLICT(name) DO UPDATE SET state = excluded.state;

-- name: DeletePluginDraft :exec
DELETE FROM plugin_drafts WHERE name = ?;

-- name: BumpPluginGeneration :exec
UPDATE plugins SET generation = generation + 1 WHERE name = ?;

-- name: ListInstalledPlugins :many
SELECT * FROM plugins ORDER BY name;

-- name: GetInstalledPlugin :one
SELECT * FROM plugins WHERE name = ?;

-- name: EnsureInstalledPlugin :exec
INSERT INTO plugins (name, enabled) VALUES (?, 1) ON CONFLICT (name) DO NOTHING;

-- name: SetPluginEnabled :execrows
UPDATE plugins SET enabled = @enabled WHERE name = @name;

-- name: SetPluginToolsConfig :execrows
UPDATE plugins SET tools_config = @config WHERE name = @name;

-- name: DeleteInstalledPlugin :execrows
DELETE FROM plugins WHERE name = ?;

-- name: ListSources :many
SELECT * FROM sources ORDER BY plugin_name, name, id;

-- name: ListPluginSources :many
SELECT * FROM sources WHERE plugin_name = ? ORDER BY name, id;

-- name: GetSource :one
SELECT * FROM sources WHERE id = ?;

-- name: GetSourceState :one
SELECT sources.*
FROM sources JOIN plugins ON plugins.name = sources.plugin_name
WHERE sources.id = ? AND sources.enabled = 1 AND plugins.enabled = 1;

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
    AND plugins.enabled = 1);

-- name: ListPollSources :many
SELECT sources.id FROM sources JOIN plugins ON plugins.name = sources.plugin_name
WHERE sources.enabled = 1 AND plugins.enabled = 1
ORDER BY sources.id;

-- name: ClaimPluginPoll :execrows
UPDATE sources SET polled_at = @now
WHERE sources.id = @id AND sources.generation = sqlc.arg(source_generation) AND sources.enabled = 1
  AND (polled_at IS NULL OR polled_at <= CAST(@due_before AS INTEGER))
  AND EXISTS (SELECT 1 FROM plugins WHERE plugins.name = sources.plugin_name
    AND plugins.enabled = 1);

-- name: FinishPluginPoll :execrows
UPDATE sources SET poll_cursor = @poll_cursor, last_run = @last_run, last_error = ''
WHERE sources.id = @id AND sources.generation = sqlc.arg(source_generation) AND sources.enabled = 1
  AND EXISTS (SELECT 1 FROM plugins WHERE plugins.name = sources.plugin_name
    AND plugins.enabled = 1);

-- name: ListBotPluginTools :many
SELECT plugin_name, tool_name FROM bot_plugin_tools WHERE bot_id = ? ORDER BY plugin_name, tool_name;

-- name: AddBotPluginTool :exec
INSERT INTO bot_plugin_tools (bot_id, plugin_name, tool_name) VALUES (?, ?, ?);

-- name: ListPluginToolGrants :many
SELECT bot_id, tool_name FROM bot_plugin_tools WHERE plugin_name = ? ORDER BY bot_id, tool_name;

-- name: DeletePluginToolGrant :execrows
DELETE FROM bot_plugin_tools WHERE plugin_name = @plugin_name AND tool_name = @tool_name AND bot_id = @bot_id;

-- name: GetPluginToolState :one
SELECT p.tools_config
FROM bot_plugin_tools g JOIN plugins p ON p.name = g.plugin_name
WHERE g.bot_id = @bot_id AND g.plugin_name = @plugin_name AND g.tool_name = @tool_name AND p.enabled = 1;

-- name: ListBotToolPlugins :many
SELECT p.name, g.tool_name
FROM bot_plugin_tools g JOIN plugins p ON p.name = g.plugin_name
WHERE g.bot_id = ? AND p.enabled = 1 ORDER BY p.name, g.tool_name;

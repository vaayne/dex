-- name: ListMCPServers :many
SELECT bot_id, name, config FROM mcp_servers
WHERE ((mcp_servers.bot_id = '' OR mcp_servers.bot_id = @key) AND NOT EXISTS (SELECT 1 FROM project_runtimes WHERE runtime_key = @key))
 OR EXISTS (SELECT 1 FROM runtime_mcp r WHERE r.runtime_key = @key AND r.bot_id = mcp_servers.bot_id AND r.name = mcp_servers.name)
ORDER BY bot_id, position;

-- name: GetMCPServer :one
SELECT config FROM mcp_servers WHERE bot_id = ? AND name = ?;

-- name: SetMCPServer :exec
INSERT INTO mcp_servers (bot_id, name, config, position, updated_at)
VALUES (sqlc.arg(bot_id), sqlc.arg(name), sqlc.arg(config),
    (SELECT coalesce(max(position), 0) + 1 FROM mcp_servers WHERE bot_id = sqlc.arg(bot_id)),
    unixepoch())
ON CONFLICT (bot_id, name) DO UPDATE SET config = excluded.config, updated_at = excluded.updated_at;

-- name: RemoveMCPServer :execrows
DELETE FROM mcp_servers WHERE bot_id = ? AND name = ?;

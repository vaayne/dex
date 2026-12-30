-- name: ListToolModels :many
SELECT * FROM bot_tool_models WHERE bot_id = ? ORDER BY slot;

-- name: GetToolModel :one
SELECT * FROM bot_tool_models WHERE bot_id = ? AND slot = ?;

-- name: SetToolModel :exec
INSERT INTO bot_tool_models (bot_id, slot, provider, model_id, capability, revision)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (bot_id, slot) DO UPDATE SET
    provider = excluded.provider, model_id = excluded.model_id,
    capability = excluded.capability, revision = excluded.revision;

-- name: ClearToolModel :exec
DELETE FROM bot_tool_models WHERE bot_id = ? AND slot = ?;

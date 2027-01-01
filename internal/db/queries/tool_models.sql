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

-- name: ListToolModelBots :many
SELECT DISTINCT b.id FROM active_profiles b
JOIN bot_tool_models m ON m.bot_id IN ('', b.id)
WHERE m.provider = ? AND (m.bot_id = b.id OR NOT EXISTS (
    SELECT 1 FROM bot_tool_models local
    WHERE local.bot_id = b.id AND local.slot = m.slot AND local.capability != 'inherit'
));

-- name: ListInheritingBots :many
SELECT b.id FROM active_profiles b WHERE NOT EXISTS (
    SELECT 1 FROM bot_tool_models local
    WHERE local.bot_id = b.id AND local.slot = ? AND local.capability != 'inherit'
);

-- name: RuntimeToolRevision :one
SELECT revision FROM runtime_tool_models WHERE runtime_key = ? AND slot = ?;

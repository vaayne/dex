-- name: ListInstalledPlugins :many
SELECT * FROM plugins ORDER BY name;

-- name: GetInstalledPlugin :one
SELECT * FROM plugins WHERE name = ?;

-- name: EnsureInstalledPlugin :execrows
INSERT INTO plugins (name, enabled) VALUES (?, 1) ON CONFLICT (name) DO NOTHING;

-- name: SetPluginEnabled :execrows
UPDATE plugins SET enabled = @enabled WHERE name = @name;

-- name: SetPluginToolsConfig :execrows
UPDATE plugins SET tools_config = @config WHERE name = @name;

-- name: DeleteInstalledPlugin :execrows
DELETE FROM plugins WHERE name = ?;

-- name: ListEventSubscriptions :many
SELECT * FROM event_subscriptions WHERE user_id = ? ORDER BY plugin_name, name, id;

-- name: ListPluginEventSubscriptions :many
SELECT * FROM event_subscriptions WHERE plugin_name = ? ORDER BY name, id;

-- name: GetEventSubscription :one
SELECT * FROM event_subscriptions WHERE id = ?;

-- name: GetUserEventSubscription :one
SELECT * FROM event_subscriptions WHERE id = @id AND user_id = @user_id;

-- name: GetAccountWebhookSubscriptionState :one
SELECT * FROM event_subscriptions
WHERE id = ? AND plugin_name = 'webhook' AND enabled = 1 AND account_grant <> '';

-- name: GetEventSubscriptionState :one
SELECT event_subscriptions.*
FROM event_subscriptions JOIN plugins ON plugins.name = event_subscriptions.plugin_name
WHERE event_subscriptions.id = ? AND event_subscriptions.enabled = 1 AND plugins.enabled = 1;

-- name: CreateEventSubscription :one
INSERT INTO event_subscriptions (id, plugin_name, name, enabled, config, bot_id, mode, interval_seconds, notify_bot_id, user_id, account_grant)
VALUES (@id, @plugin_name, @name, @enabled, @config, @bot_id, @mode, @interval_seconds, @notify_bot_id, coalesce(nullif(CAST(@user_id AS TEXT), ''), 'owner'), @account_grant) RETURNING *;

-- name: UpdateEventSubscription :one
UPDATE event_subscriptions SET name = @name, enabled = @enabled, config = @config,
    mode = @mode, interval_seconds = @interval_seconds, notify_bot_id = @notify_bot_id, account_grant = @account_grant, generation = generation + 1
WHERE id = @id AND bot_id = @bot_id AND user_id = coalesce(nullif(CAST(@user_id AS TEXT), ''), 'owner') RETURNING *;

-- name: GetEventSubscriptionEventSession :one
SELECT * FROM sessions WHERE user_id = 'owner' AND channel_key = 'event:' || CAST(@subscription_id AS TEXT);

-- name: GetUserEventSubscriptionSession :one
-- The stable channel key also locates the read-only Session after subscription deletion.
SELECT * FROM sessions WHERE user_id = @user_id AND channel_key = 'event:' || CAST(@subscription_id AS TEXT);

-- name: SetEventSubscriptionPreferences :execrows
UPDATE event_subscriptions SET preferences = @preferences WHERE id = @id;

-- name: BumpPluginEventSubscription :exec
UPDATE event_subscriptions SET generation = generation + 1 WHERE id = @id;

-- name: DeleteEventSubscription :execrows
DELETE FROM event_subscriptions WHERE id = ?;

-- name: FinishPluginDelivery :execrows
UPDATE event_subscriptions SET last_run = @last_run, last_error = @last_error
WHERE event_subscriptions.id = @id AND event_subscriptions.generation = sqlc.arg(subscription_generation) AND event_subscriptions.enabled = 1
  AND EXISTS (SELECT 1 FROM plugins WHERE plugins.name = event_subscriptions.plugin_name
    AND plugins.enabled = 1);

-- name: FinishAccountWebhookDelivery :execrows
UPDATE event_subscriptions SET last_run = @last_run, last_error = ''
WHERE id = @id AND generation = @subscription_generation AND enabled = 1 AND plugin_name = 'webhook';

-- name: ListPollEventSubscriptions :many
SELECT event_subscriptions.id FROM event_subscriptions JOIN plugins ON plugins.name = event_subscriptions.plugin_name
WHERE event_subscriptions.enabled = 1 AND plugins.enabled = 1
ORDER BY event_subscriptions.id;

-- name: ClaimPluginPoll :execrows
UPDATE event_subscriptions SET polled_at = @now
WHERE event_subscriptions.id = @id AND event_subscriptions.generation = sqlc.arg(subscription_generation) AND event_subscriptions.enabled = 1
  AND (polled_at IS NULL OR polled_at <= CAST(@due_before AS INTEGER))
  AND EXISTS (SELECT 1 FROM plugins WHERE plugins.name = event_subscriptions.plugin_name
    AND plugins.enabled = 1);

-- name: FinishPluginPoll :execrows
UPDATE event_subscriptions SET poll_cursor = @poll_cursor, last_run = @last_run, last_error = ''
WHERE event_subscriptions.id = @id AND event_subscriptions.generation = sqlc.arg(subscription_generation) AND event_subscriptions.enabled = 1
  AND EXISTS (SELECT 1 FROM plugins WHERE plugins.name = event_subscriptions.plugin_name
    AND plugins.enabled = 1);

-- name: ListBotPluginTools :many
SELECT plugin_name, tool_name FROM effective_plugin_tools WHERE bot_id = ? ORDER BY plugin_name, tool_name;

-- name: AddBotPluginTool :exec
INSERT INTO bot_plugin_tools (bot_id, plugin_name, tool_name) VALUES (?, ?, ?);

-- name: ListPluginToolGrants :many
SELECT bot_id, tool_name FROM effective_plugin_tools WHERE plugin_name = ? ORDER BY bot_id, tool_name;

-- name: DeletePluginToolGrant :execrows
DELETE FROM bot_plugin_tools WHERE plugin_name = @plugin_name AND tool_name = @tool_name AND bot_id = @bot_id;

-- name: GetPluginToolState :one
SELECT p.tools_config
FROM effective_plugin_tools g JOIN plugins p ON p.name = g.plugin_name
WHERE g.bot_id = @bot_id AND g.plugin_name = @plugin_name AND g.tool_name = @tool_name AND p.enabled = 1;

-- name: ListBotToolPlugins :many
SELECT p.name, g.tool_name
FROM effective_plugin_tools g JOIN plugins p ON p.name = g.plugin_name
WHERE g.bot_id = ? AND p.enabled = 1 ORDER BY p.name, g.tool_name;

-- name: ListSharedPluginTools :many
SELECT tool_name FROM shared_plugin_tools WHERE plugin_name = ? ORDER BY tool_name;

-- name: SharePluginTool :exec
INSERT INTO shared_plugin_tools (plugin_name, tool_name) VALUES (?, ?);

-- name: UnsharePluginTool :exec
DELETE FROM shared_plugin_tools WHERE plugin_name = ? AND tool_name = ?;

-- name: ClearPluginGrants :exec
DELETE FROM bot_plugin_tools WHERE plugin_name = ?;

-- name: ClearSharedPluginTools :exec
DELETE FROM shared_plugin_tools WHERE plugin_name = ?;

-- name: BlockSharedPluginTool :exec
INSERT INTO blocked_plugin_tools (bot_id, plugin_name, tool_name)
SELECT @bot_id, plugin_name, tool_name FROM shared_plugin_tools s
WHERE s.plugin_name = @plugin_name AND s.tool_name = @tool_name;

-- name: UnblockSharedPluginTool :execrows
DELETE FROM blocked_plugin_tools WHERE bot_id = ? AND plugin_name = ? AND tool_name = ?;

-- name: SkipPriorAccountEventIntake :exec
UPDATE event_subscriptions SET consumed_seq = max(consumed_seq, coalesce((
  SELECT max(received_seq) FROM events WHERE subscription_id = @id
), 0)) WHERE id = @id;

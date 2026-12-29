-- name: SaveAccountChannelInput :exec
INSERT INTO account_channel_inputs (submission_id, runtime_id, account_grant) VALUES (?, ?, ?);

-- name: AccountChannelInput :one
SELECT a.runtime_id, a.account_grant FROM account_channel_inputs a
JOIN submissions s ON s.id = a.submission_id
JOIN sessions c ON c.id = s.session_id AND c.user_id = s.user_id
JOIN bot_workspaces w ON w.runtime_id = a.runtime_id AND w.user_id = c.user_id AND (w.bot_id = c.bot_id OR c.parent_id IS NOT NULL)
WHERE a.submission_id = @id AND s.session_id = @session_id AND s.user_id = @user_id
  AND s.source = 'user' AND s.channel_revoked = 0;

-- name: SaveAccountChannelBinding :exec
INSERT INTO account_channel_bindings (runtime_id, platform, generation, bot_grant)
VALUES (?, ?, ?, ?)
ON CONFLICT(runtime_id, platform) DO UPDATE SET generation = excluded.generation, bot_grant = excluded.bot_grant;

-- name: DeleteAccountChannelBinding :exec
DELETE FROM account_channel_bindings WHERE runtime_id = ? AND platform = ?;

-- name: AccountChannelBinding :one
SELECT w.user_id, w.bot_id, a.runtime_id, a.platform, a.generation, a.bot_grant
FROM account_channel_bindings a JOIN bot_workspaces w ON w.runtime_id = a.runtime_id
WHERE a.runtime_id = ? AND a.platform = ?;

-- name: ListAccountChannelBindings :many
SELECT runtime_id, platform FROM account_channel_bindings ORDER BY runtime_id, platform;

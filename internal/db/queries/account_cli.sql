-- name: ListAccountCLIProviders :many
SELECT providers.id, providers.name, args, runner_id, models
FROM providers
JOIN users ON users.id = providers.owner_id
WHERE users.id = @user_id AND users.disabled_at IS NULL
  AND api = 'oar' AND (models <> '' OR users.role = 'admin')
  AND (runner_id NOT IN ('', 'local') OR users.role = 'admin')
ORDER BY providers.name, providers.id;

-- name: SaveAccountCLIProvider :one
INSERT INTO providers (id, owner_id, name, api, args, runner_id, models, created_at)
SELECT sqlc.arg(id), users.id, @name, 'oar', @args, @runner_id, @models,
    max(CAST(@now AS INTEGER), coalesce((SELECT last_created_at + 1
        FROM account_deleted_providers WHERE provider_id = sqlc.arg(id)), 0))
FROM users WHERE users.id = @user_id AND users.disabled_at IS NULL
ON CONFLICT(id) DO UPDATE SET name = excluded.name, args = excluded.args,
    runner_id = excluded.runner_id, models = excluded.models,
    created_at = max(providers.created_at + 1, excluded.created_at)
WHERE providers.owner_id = excluded.owner_id AND providers.api = 'oar' AND providers.runner_id = excluded.runner_id
RETURNING *;

-- name: FinishAccountCLIInput :execrows
UPDATE operations SET result = @result
WHERE user_id = @user_id AND key = @key AND session_id = @session_id
  AND action = 'account-cli' AND result = '';

-- name: ResetUnsentAccountCLIInput :execrows
DELETE FROM operations
WHERE user_id = @user_id AND key = @key AND session_id = @session_id
  AND action = 'account-cli' AND result = '';

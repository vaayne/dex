-- +goose Up
CREATE TABLE providers_new (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    api TEXT NOT NULL CHECK (
        api IN ('', 'openai-completions', 'openai-responses', 'anthropic-messages', 'acp', 'oar')
    ),
    base_url TEXT NOT NULL DEFAULT '',
    api_key TEXT NOT NULL DEFAULT '',
    models TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    command TEXT NOT NULL DEFAULT '',
    runner_id TEXT NOT NULL DEFAULT '',
    args TEXT NOT NULL DEFAULT '',
    auto_approve INTEGER NOT NULL DEFAULT 0 CHECK (auto_approve IN (0, 1)),
    model_configs TEXT NOT NULL DEFAULT ''
) STRICT;

INSERT INTO providers_new (id, name, api, base_url, api_key, models, created_at, command, runner_id, args, auto_approve, model_configs)
SELECT id, name, api, base_url, api_key, models, created_at, command, runner_id, args, auto_approve, model_configs
FROM providers;

DROP TABLE providers;
ALTER TABLE providers_new RENAME TO providers;

-- +goose Down
CREATE TABLE providers_new (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    api TEXT NOT NULL CHECK (
        api IN ('', 'openai-completions', 'openai-responses', 'anthropic-messages', 'acp')
    ),
    base_url TEXT NOT NULL DEFAULT '',
    api_key TEXT NOT NULL DEFAULT '',
    models TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    command TEXT NOT NULL DEFAULT '',
    runner_id TEXT NOT NULL DEFAULT '',
    args TEXT NOT NULL DEFAULT '',
    auto_approve INTEGER NOT NULL DEFAULT 0 CHECK (auto_approve IN (0, 1)),
    model_configs TEXT NOT NULL DEFAULT ''
) STRICT;

INSERT INTO providers_new (id, name, api, base_url, api_key, models, created_at, command, runner_id, args, auto_approve, model_configs)
SELECT id, name, api, base_url, api_key, models, created_at, command, runner_id, args, auto_approve, model_configs
FROM providers WHERE api <> 'oar';

DROP TABLE providers;
ALTER TABLE providers_new RENAME TO providers;

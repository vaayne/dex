-- +goose Up
CREATE TABLE providers_new (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    api TEXT NOT NULL CHECK (
        api IN ('', 'openai-completions', 'openai-responses', 'anthropic-messages', 'bedrock-converse-stream', 'azure-openai', 'google-generative-ai', 'oar')
    ),
    base_url TEXT NOT NULL DEFAULT '',
    api_key TEXT NOT NULL DEFAULT '',
    models TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    command TEXT NOT NULL DEFAULT '',
    runner_id TEXT NOT NULL DEFAULT '',
    args TEXT NOT NULL DEFAULT '',
    model_configs TEXT NOT NULL DEFAULT '',
    directory_id TEXT NOT NULL DEFAULT '',
    legacy_route TEXT NOT NULL DEFAULT '',
    connection TEXT NOT NULL DEFAULT '',
    session_token TEXT NOT NULL DEFAULT ''
) STRICT;

INSERT INTO providers_new (
       id, name, api, base_url, api_key, models, created_at, command, runner_id, args,
       model_configs, directory_id, legacy_route, connection, session_token
)
SELECT id, name, api, base_url, api_key, models, created_at, command, runner_id, args,
       model_configs, directory_id, legacy_route, connection, session_token
FROM providers;
DROP TABLE providers;
ALTER TABLE providers_new RENAME TO providers;

-- +goose Down
-- Fail atomically if a Google connection still needs the newer schema.
CREATE TABLE providers_new (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    api TEXT NOT NULL CHECK (
        api IN ('', 'openai-completions', 'openai-responses', 'anthropic-messages', 'bedrock-converse-stream', 'azure-openai', 'oar')
    ),
    base_url TEXT NOT NULL DEFAULT '',
    api_key TEXT NOT NULL DEFAULT '',
    models TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    command TEXT NOT NULL DEFAULT '',
    runner_id TEXT NOT NULL DEFAULT '',
    args TEXT NOT NULL DEFAULT '',
    model_configs TEXT NOT NULL DEFAULT '',
    directory_id TEXT NOT NULL DEFAULT '',
    legacy_route TEXT NOT NULL DEFAULT '',
    connection TEXT NOT NULL DEFAULT '',
    session_token TEXT NOT NULL DEFAULT ''
) STRICT;

INSERT INTO providers_new (
       id, name, api, base_url, api_key, models, created_at, command, runner_id, args,
       model_configs, directory_id, legacy_route, connection, session_token
)
SELECT id, name, api, base_url, api_key, models, created_at, command, runner_id, args,
       model_configs, directory_id, legacy_route, connection, session_token
FROM providers;
DROP TABLE providers;
ALTER TABLE providers_new RENAME TO providers;

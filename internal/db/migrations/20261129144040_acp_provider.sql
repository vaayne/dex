-- +goose Up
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
    command TEXT NOT NULL DEFAULT ''
) STRICT;

INSERT INTO providers_new (id, name, api, base_url, api_key, models, created_at)
SELECT id, name, api, base_url, api_key, models, created_at FROM providers;

DROP TABLE providers;
ALTER TABLE providers_new RENAME TO providers;

CREATE TABLE acp_bindings (
    session_id INTEGER PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
    provider_id TEXT NOT NULL,
    host_key TEXT NOT NULL,
    creation_started INTEGER NOT NULL DEFAULT 0 CHECK (creation_started IN (0, 1)),
    external_id TEXT CHECK (external_id IS NULL OR (creation_started = 1 AND length(external_id) > 0)),
    process_group INTEGER NOT NULL DEFAULT 0 CHECK (process_group BETWEEN 0 AND 2147483647),
    UNIQUE (provider_id, host_key, external_id)
) STRICT;

CREATE TABLE acp_attempts (
    submission_id TEXT PRIMARY KEY NOT NULL REFERENCES submissions(id) ON DELETE CASCADE,
    answer TEXT,
    failure TEXT,
    CHECK (answer IS NULL OR failure IS NULL)
) STRICT;

-- +goose Down
DROP TABLE acp_attempts;
DROP TABLE acp_bindings;

CREATE TABLE providers_old (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    api TEXT NOT NULL CHECK (
        api IN ('', 'openai-completions', 'openai-responses', 'anthropic-messages')
    ),
    base_url TEXT NOT NULL DEFAULT '',
    api_key TEXT NOT NULL DEFAULT '',
    models TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
) STRICT;

-- Older versions cannot use ACP providers.
INSERT INTO providers_old (id, name, api, base_url, api_key, models, created_at)
SELECT id, name, api, base_url, api_key, models, created_at FROM providers WHERE api <> 'acp';

DROP TABLE providers;
ALTER TABLE providers_old RENAME TO providers;

-- +goose Up
CREATE TABLE cli_bindings_new (
    session_id INTEGER PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
    provider_id TEXT NOT NULL,
    host_key TEXT NOT NULL,
    external_id TEXT CHECK (external_id IS NULL OR length(external_id) > 0),
    process_group INTEGER NOT NULL DEFAULT 0 CHECK (process_group BETWEEN 0 AND 2147483647),
    runner_id TEXT NOT NULL DEFAULT 'local',
    cwd TEXT NOT NULL DEFAULT '',
    seen_input INTEGER NOT NULL DEFAULT 0,
    usage_json TEXT NOT NULL DEFAULT '',
    instructions_hash TEXT NOT NULL DEFAULT '',
    model_id TEXT NOT NULL DEFAULT '',
    command TEXT NOT NULL DEFAULT '',
    runtime TEXT NOT NULL DEFAULT '',
    UNIQUE (provider_id, host_key, external_id)
) STRICT;

INSERT INTO cli_bindings_new (session_id, provider_id, host_key, external_id, process_group, runner_id, cwd, seen_input, usage_json, instructions_hash, model_id, command, runtime)
SELECT session_id, provider_id, host_key, external_id, process_group, runner_id, cwd, seen_input, usage_json, instructions_hash, model_id, command, runtime
FROM cli_bindings;

DROP TABLE cli_bindings;
ALTER TABLE cli_bindings_new RENAME TO cli_bindings;

-- +goose Down
CREATE TABLE cli_bindings_new (
    session_id INTEGER PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
    provider_id TEXT NOT NULL,
    host_key TEXT NOT NULL,
    creation_started INTEGER NOT NULL DEFAULT 0 CHECK (creation_started IN (0, 1)),
    external_id TEXT CHECK (external_id IS NULL OR (creation_started = 1 AND length(external_id) > 0)),
    process_group INTEGER NOT NULL DEFAULT 0 CHECK (process_group BETWEEN 0 AND 2147483647),
    runner_id TEXT NOT NULL DEFAULT 'local',
    cwd TEXT NOT NULL DEFAULT '',
    seen_input INTEGER NOT NULL DEFAULT 0,
    usage_json TEXT NOT NULL DEFAULT '',
    instructions_hash TEXT NOT NULL DEFAULT '',
    model_id TEXT NOT NULL DEFAULT '',
    command TEXT NOT NULL DEFAULT '',
    runtime TEXT NOT NULL DEFAULT '',
    UNIQUE (provider_id, host_key, external_id)
) STRICT;

INSERT INTO cli_bindings_new (session_id, provider_id, host_key, external_id, process_group, runner_id, cwd, seen_input, usage_json, instructions_hash, model_id, command, runtime, creation_started)
SELECT session_id, provider_id, host_key, external_id, process_group, runner_id, cwd, seen_input, usage_json, instructions_hash, model_id, command, runtime, external_id IS NOT NULL
FROM cli_bindings;

DROP TABLE cli_bindings;
ALTER TABLE cli_bindings_new RENAME TO cli_bindings;

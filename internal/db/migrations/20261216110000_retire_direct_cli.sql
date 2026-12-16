-- +goose Up
-- A queued input must not inherit another model when its selection disappears.
-- Existing native inputs recover by request ID before new admission.
INSERT INTO acp_attempts (submission_id, failure)
SELECT s.id, 'The selected CLI provider was removed.'
FROM submissions s
JOIN sessions c ON c.id = s.session_id
JOIN bots b ON b.id = c.bot_id
JOIN providers p ON p.id = CASE WHEN c.model_id = '' THEN b.model_provider ELSE c.model_provider END
WHERE s.status = 'pending' AND s.admitted_at IS NULL AND s.source <> 'reset' AND p.api = 'acp'
ON CONFLICT(submission_id) DO NOTHING;

-- A Bot cannot select a fallback without a primary model.
UPDATE bots SET model_provider = '', model_id = '', fallback_provider = '', fallback_model_id = ''
WHERE model_provider IN (SELECT id FROM providers WHERE api = 'acp');
UPDATE bots SET fallback_provider = '', fallback_model_id = ''
WHERE fallback_provider IN (SELECT id FROM providers WHERE api = 'acp');
UPDATE sessions SET model_provider = '', model_id = ''
WHERE model_provider IN (SELECT id FROM providers WHERE api = 'acp');
ALTER TABLE sessions DROP COLUMN acp_mode;

-- A claim is the replay barrier even if its provider no longer exists.
ALTER TABLE acp_attempts RENAME TO cli_attempts;
-- Old bindings do not identify the model. Retain only process cleanup data.
DELETE FROM acp_bindings WHERE process_group = 0;
UPDATE acp_bindings SET external_id = NULL, creation_started = 0, seen_input = 0, usage_json = '', instructions_hash = '';
ALTER TABLE acp_bindings RENAME TO cli_bindings;
ALTER TABLE cli_bindings ADD COLUMN model_id TEXT NOT NULL DEFAULT '';
ALTER TABLE cli_bindings ADD COLUMN command TEXT NOT NULL DEFAULT '';
ALTER TABLE cli_bindings ADD COLUMN runtime TEXT NOT NULL DEFAULT '';

CREATE TABLE providers_new (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    api TEXT NOT NULL CHECK (
        api IN ('', 'openai-completions', 'openai-responses', 'anthropic-messages', 'oar')
    ),
    base_url TEXT NOT NULL DEFAULT '',
    api_key TEXT NOT NULL DEFAULT '',
    models TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    command TEXT NOT NULL DEFAULT '',
    runner_id TEXT NOT NULL DEFAULT '',
    args TEXT NOT NULL DEFAULT '',
    model_configs TEXT NOT NULL DEFAULT ''
) STRICT;

INSERT INTO providers_new (id, name, api, base_url, api_key, models, created_at, command, runner_id, args, model_configs)
SELECT id, name, api, base_url, api_key, models, created_at, command, runner_id, args, model_configs
FROM providers WHERE api <> 'acp';

DROP TABLE providers;
ALTER TABLE providers_new RENAME TO providers;

-- +goose Down
ALTER TABLE sessions ADD COLUMN acp_mode TEXT NOT NULL DEFAULT '';
ALTER TABLE cli_attempts RENAME TO acp_attempts;
ALTER TABLE cli_bindings DROP COLUMN runtime;
ALTER TABLE cli_bindings DROP COLUMN command;
ALTER TABLE cli_bindings DROP COLUMN model_id;
ALTER TABLE cli_bindings RENAME TO acp_bindings;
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

INSERT INTO providers_new (id, name, api, base_url, api_key, models, created_at, command, runner_id, args, model_configs)
SELECT id, name, api, base_url, api_key, models, created_at, command, runner_id, args, model_configs
FROM providers;

DROP TABLE providers;
ALTER TABLE providers_new RENAME TO providers;

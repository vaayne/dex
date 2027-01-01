-- +goose Up
-- SQLite updates dependent foreign keys and cleanup triggers on rename.
-- Resource ownership survives conversion. The public Bot identity does not.
ALTER TABLE bots RENAME TO execution_profiles;
CREATE TABLE bots (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    model_provider TEXT NOT NULL,
    model_id TEXT NOT NULL,
    instructions TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
, fallback_provider TEXT NOT NULL DEFAULT '', fallback_model_id TEXT NOT NULL DEFAULT '', context_window INTEGER CHECK (context_window > 0), primary_notification_target TEXT, thinking_level TEXT NOT NULL DEFAULT '' CHECK (
    thinking_level IN ('', 'off', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max')
), avatar TEXT NOT NULL DEFAULT '' CHECK (
    avatar = '' OR avatar = 'upload' OR avatar LIKE 'bloub:%' OR avatar LIKE 'mascot:%'
)) STRICT;
INSERT INTO bots SELECT * FROM execution_profiles;

-- While a Bot exists, the profile is only a foreign key anchor. The public
-- row is the sole source of its configuration. Pairing triggers maintain the
-- notification reference on both sides.
UPDATE execution_profiles SET name='', model_provider='', model_id='', instructions='',
    fallback_provider='', fallback_model_id='', context_window=NULL, thinking_level='', avatar='';

-- SQLite rewrites this view on rename. Display names must come from the
-- live Bot or Project, never the retained execution profile.
DROP VIEW channel_destinations;
CREATE VIEW channel_destinations AS
SELECT c.*, m.bot_id, m.project_id, coalesce(p.name,b.name) AS name
FROM channels c JOIN main_sessions m ON m.id=c.target_session_id
JOIN bots b ON b.id=m.bot_id LEFT JOIN projects p ON p.id=m.project_id;

-- +goose StatementBegin
CREATE TRIGGER create_execution_profile AFTER INSERT ON bots BEGIN
    INSERT INTO execution_profiles (id, name, model_provider, model_id, created_at)
    VALUES (NEW.id, '', '', '', NEW.created_at);
END;
-- +goose StatementEnd

-- Channel pairing updates the profile. Keep the public target in sync.
-- +goose StatementBegin
CREATE TRIGGER sync_notification_target AFTER UPDATE OF primary_notification_target ON execution_profiles
WHEN NEW.primary_notification_target IS NOT OLD.primary_notification_target
BEGIN
    UPDATE bots SET primary_notification_target = NEW.primary_notification_target
    WHERE id = NEW.id AND primary_notification_target IS NOT NEW.primary_notification_target;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER set_notification_target AFTER UPDATE OF primary_notification_target ON bots
BEGIN
    UPDATE execution_profiles SET primary_notification_target = NEW.primary_notification_target WHERE id = NEW.id;
END;
-- +goose StatementEnd

CREATE TABLE project_conversions (
    request_id TEXT PRIMARY KEY,
    source_id TEXT NOT NULL,
    preview_digest TEXT NOT NULL,
    current_preview TEXT NOT NULL CHECK (json_valid(current_preview)),
    project_id TEXT NOT NULL UNIQUE,
    project_name TEXT NOT NULL,
    phase TEXT NOT NULL DEFAULT 'draining' CHECK (phase IN ('draining', 'releasing', 'complete','expired','cancelled')),
    created_at INTEGER NOT NULL
) STRICT;

CREATE INDEX sessions_fork_source ON sessions(forked_from) WHERE forked_from IS NOT NULL;
CREATE INDEX conversion_by_source ON project_conversions(source_id,phase);
CREATE UNIQUE INDEX active_conversion ON project_conversions(source_id) WHERE phase IN ('draining','releasing');
-- A crash can separate a platform send from the receipt transaction.
CREATE TABLE conversion_sends (
    message_id TEXT PRIMARY KEY REFERENCES outbox_messages(id) ON DELETE CASCADE,
    source_id TEXT NOT NULL,
    protected INTEGER NOT NULL CHECK(protected IN (0,1))
) STRICT;
CREATE INDEX conversion_sends_source ON conversion_sends(source_id);

-- +goose StatementBegin
CREATE TRIGGER settle_conversion_send AFTER UPDATE OF status, attempts, rendered_message ON outbox_messages
BEGIN
    DELETE FROM conversion_sends WHERE message_id=NEW.id;
END;
-- +goose StatementEnd

-- Keep one copy of each validated payload. The queue holds only receipt IDs.
CREATE TABLE conversion_inputs (
    submission_id TEXT PRIMARY KEY REFERENCES submissions(id) ON DELETE CASCADE,
    request_id TEXT NOT NULL REFERENCES project_conversions(request_id)
) STRICT;

-- +goose StatementBegin
CREATE TRIGGER hold_conversion_inputs AFTER INSERT ON submissions
WHEN NEW.status = 'pending' AND NEW.source IN ('user','automation','reset','dream','event','event_report','task','wake')
BEGIN
    INSERT INTO conversion_inputs(submission_id, request_id)
    SELECT NEW.id, j.request_id FROM sessions s JOIN project_conversions j ON j.source_id = s.bot_id
    WHERE s.id = NEW.session_id AND j.phase = 'draining';
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER pass_conversion_answers AFTER UPDATE OF answer_submission_id ON questions
WHEN NEW.answer_submission_id IS NOT NULL
BEGIN
    DELETE FROM conversion_inputs WHERE submission_id = NEW.answer_submission_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER finish_conversion_input AFTER UPDATE OF status, admitted_at ON submissions
WHEN NEW.status <> 'pending' OR NEW.admitted_at IS NOT NULL
BEGIN
    DELETE FROM conversion_inputs WHERE submission_id = NEW.id;
END;
-- +goose StatementEnd

CREATE TABLE converted_tasks (
    task_id TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
    storage_key TEXT NOT NULL REFERENCES execution_profiles(id),
    project_id TEXT NOT NULL REFERENCES projects(id)
) STRICT;

-- +goose StatementBegin
CREATE TRIGGER release_converted_task AFTER UPDATE OF assignee_bot_id, project_id ON tasks
WHEN NEW.assignee_bot_id <> 'coordinator' OR EXISTS (SELECT 1 FROM converted_tasks t WHERE t.task_id = NEW.id AND t.project_id IS NOT NEW.project_id)
BEGIN
    DELETE FROM converted_tasks WHERE task_id = NEW.id;
END;
-- +goose StatementEnd

-- A delegated tree belongs to its root, even if the executor converts first.
-- A projectless root has a temporary domain. When the root converts, only
-- its binding keys change. The runtime and its grant snapshot stay intact.
CREATE TABLE execution_domains (
    id TEXT PRIMARY KEY,
    project_id TEXT UNIQUE REFERENCES projects(id),
    CHECK (CASE WHEN project_id IS NULL THEN id GLOB 'bot:?*' ELSE id=project_id END)
) STRICT;
INSERT INTO execution_domains SELECT id,id FROM projects;

-- +goose StatementBegin
CREATE TRIGGER register_execution_domain AFTER INSERT ON projects BEGIN
    UPDATE execution_domains SET id=NEW.id, project_id=NEW.id
    WHERE id='bot:' || (SELECT source_id FROM project_conversions WHERE project_id=NEW.id AND phase='draining');
    INSERT INTO execution_domains VALUES(NEW.id,NEW.id) ON CONFLICT(id) DO NOTHING;
END;
-- +goose StatementEnd

CREATE TABLE session_storage (
    session_id INTEGER PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
    storage_key TEXT NOT NULL REFERENCES execution_profiles(id),
    project_id TEXT NOT NULL REFERENCES execution_domains(id) ON UPDATE CASCADE
) STRICT;

-- +goose StatementBegin
CREATE TRIGGER register_delegation_domain BEFORE INSERT ON session_storage
WHEN NEW.project_id GLOB 'bot:?*'
BEGIN
    INSERT INTO execution_domains(id) VALUES(NEW.project_id) ON CONFLICT(id) DO NOTHING;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER inherit_session_storage AFTER INSERT ON sessions
WHEN NEW.bot_id = 'coordinator'
AND (NEW.parent_id IS NOT NULL OR NEW.forked_from IS NOT NULL)
BEGIN
    INSERT INTO session_storage(session_id, storage_key, project_id)
    SELECT NEW.id, b.storage_key, b.project_id FROM session_storage b JOIN execution_domains d ON d.id=b.project_id
    WHERE b.session_id = coalesce(NEW.forked_from, NEW.parent_id) AND d.project_id IS NEW.project_id;
END;
-- +goose StatementEnd

-- One runtime per existing Project. Physical keys remain stable for files and Vault.
CREATE INDEX session_storage_by_source ON session_storage(storage_key,project_id);
CREATE TABLE conversation_profiles (
    conversation_id INTEGER PRIMARY KEY REFERENCES conversation_owners(conversation_id) ON DELETE CASCADE,
    storage_key TEXT NOT NULL REFERENCES execution_profiles(id),
    project_id TEXT NOT NULL REFERENCES execution_domains(id) ON UPDATE CASCADE
) STRICT;
CREATE INDEX conversation_profiles_by_source ON conversation_profiles(storage_key,project_id);

CREATE TABLE project_runtimes (
    runtime_key TEXT PRIMARY KEY,
    storage_key TEXT NOT NULL REFERENCES execution_profiles(id),
    project_id TEXT NOT NULL REFERENCES execution_domains(id) ON UPDATE CASCADE,
    UNIQUE(storage_key, project_id)
) STRICT;

CREATE INDEX session_storage_domain ON session_storage(project_id);
CREATE INDEX conversation_profiles_domain ON conversation_profiles(project_id);
CREATE INDEX project_runtimes_domain ON project_runtimes(project_id);

-- Only store references. A deleted credential or declaration loses its binding.
CREATE TABLE runtime_tool_models (
    runtime_key TEXT NOT NULL REFERENCES project_runtimes(runtime_key),
    slot TEXT NOT NULL,
    revision TEXT NOT NULL,
    PRIMARY KEY(runtime_key,slot)
) STRICT;

CREATE TABLE runtime_vault (
    runtime_key TEXT NOT NULL REFERENCES project_runtimes(runtime_key),
    kind TEXT NOT NULL,
    owner TEXT NOT NULL,
    name TEXT NOT NULL,
    PRIMARY KEY(runtime_key, kind, owner, name),
    FOREIGN KEY(kind, owner, name) REFERENCES vault_entries(kind, owner, name) ON DELETE CASCADE
) STRICT;
CREATE TABLE runtime_mcp (
    runtime_key TEXT NOT NULL REFERENCES project_runtimes(runtime_key),
    bot_id TEXT NOT NULL,
    name TEXT NOT NULL,
    PRIMARY KEY(runtime_key, bot_id, name),
    FOREIGN KEY(bot_id, name) REFERENCES mcp_servers(bot_id, name) ON DELETE CASCADE
) STRICT;

-- A previous Project retains only grants present at conversion and still active.
CREATE TABLE runtime_plugin_grants (
    runtime_key TEXT NOT NULL REFERENCES project_runtimes(runtime_key),
    plugin_name TEXT NOT NULL REFERENCES plugins(name) ON DELETE CASCADE,
    tool_name TEXT NOT NULL,
    PRIMARY KEY (runtime_key, plugin_name, tool_name)
) STRICT;

-- A later grant with the same name must not restore a revoked binding.
-- Shared scope replacement prunes bindings after it installs the entire set.
-- +goose StatementBegin
CREATE TRIGGER revoke_runtime_plugin AFTER DELETE ON bot_plugin_tools BEGIN
    DELETE FROM runtime_plugin_grants WHERE plugin_name = OLD.plugin_name AND tool_name = OLD.tool_name
      AND runtime_key IN (SELECT runtime_key FROM project_runtimes WHERE storage_key = OLD.bot_id)
      AND NOT EXISTS (SELECT 1 FROM effective_plugin_tools WHERE bot_id = OLD.bot_id
          AND plugin_name = OLD.plugin_name AND tool_name = OLD.tool_name);
END;
-- +goose StatementEnd

CREATE VIEW runtime_plugin_tools AS
SELECT bot_id, plugin_name, tool_name FROM effective_plugin_tools
UNION ALL
SELECT h.runtime_key, g.plugin_name, g.tool_name FROM project_runtimes h
JOIN runtime_plugin_grants g ON g.runtime_key = h.runtime_key
JOIN effective_plugin_tools t ON t.bot_id = h.storage_key AND t.plugin_name = g.plugin_name AND t.tool_name = g.tool_name;

-- +goose StatementBegin
CREATE TRIGGER snapshot_runtime_plugins AFTER INSERT ON project_runtimes BEGIN
    INSERT INTO runtime_tool_models
    SELECT NEW.runtime_key, slot, revision FROM bot_tool_models
    WHERE bot_id = NEW.storage_key AND capability <> 'inherit'
    UNION ALL
    SELECT NEW.runtime_key, g.slot, 'global/' || NEW.storage_key || '/' || coalesce(b.revision,'') || '/' || g.revision
    FROM bot_tool_models g LEFT JOIN bot_tool_models b ON b.bot_id = NEW.storage_key AND b.slot = g.slot
    WHERE g.bot_id = '' AND (b.slot IS NULL OR b.capability = 'inherit');
    INSERT INTO runtime_vault SELECT NEW.runtime_key, kind, owner, name FROM vault_entries
    WHERE (kind = 'dex' AND owner = '') OR (kind = 'agent' AND owner = NEW.storage_key);
    INSERT INTO runtime_mcp SELECT NEW.runtime_key, bot_id, name FROM mcp_servers
    WHERE bot_id = '' OR bot_id = NEW.storage_key;
    INSERT INTO runtime_plugin_grants SELECT DISTINCT NEW.runtime_key, plugin_name, tool_name
    FROM effective_plugin_tools WHERE bot_id = NEW.storage_key;
END;
-- +goose StatementEnd

-- Storage keys also address files and encrypted references. They must never
-- become Bot IDs again, even if the Project name changes.
CREATE TABLE project_storage (
    storage_key TEXT PRIMARY KEY CHECK (storage_key NOT IN ('', 'default', 'coordinator')),
    project_id TEXT NOT NULL UNIQUE REFERENCES projects(id)
) STRICT;

-- Preserve the saved default and Automation addresses of the original Main.
-- Never use a different Project's runtime binding to expand this set.
DROP VIEW bot_channel_addresses;
CREATE VIEW bot_channel_addresses AS
SELECT a.id, coalesce(p.storage_key,c.bot_id) AS bot_id, a.platform, a.account_id, a.peer,
       c.id AS channel_id, c.version, c.target_session_id
FROM configured_channel_addresses a JOIN channel_destinations c
ON c.id=a.channel_id AND c.platform=a.platform
LEFT JOIN project_storage p ON p.project_id=c.project_id
WHERE c.project_id IS NULL OR p.storage_key IS NOT NULL;

-- The ordinary switch trigger handles a Bot Main. A converted Project also
-- has saved references, which must not come back if the account moves back.
-- +goose StatementBegin
CREATE TRIGGER switch_converted_channel AFTER UPDATE OF target_session_id ON channels
WHEN NEW.version <> OLD.version AND EXISTS (
    SELECT 1 FROM projects p JOIN project_storage r ON p.id=r.project_id WHERE p.main_session_id=OLD.target_session_id)
BEGIN
    UPDATE execution_profiles SET primary_notification_target=NULL
    WHERE id=(SELECT storage_key FROM session_storage WHERE session_id=OLD.target_session_id)
      AND primary_notification_target IN (SELECT id FROM configured_channel_addresses WHERE channel_id=NEW.id);
    UPDATE automations SET notification_route='none', notification_target=NULL
    WHERE bot_id=(SELECT storage_key FROM session_storage WHERE session_id=OLD.target_session_id)
      AND notification_target IN (SELECT id FROM configured_channel_addresses WHERE channel_id=NEW.id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER require_session_identity BEFORE INSERT ON sessions
WHEN NOT EXISTS (SELECT 1 FROM bots WHERE id=NEW.bot_id)
BEGIN
    SELECT RAISE(ABORT, 'missing session Bot');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER reserve_project_storage BEFORE INSERT ON bots
WHEN EXISTS (SELECT 1 FROM project_storage WHERE storage_key = NEW.id) OR EXISTS (SELECT 1 FROM project_runtimes WHERE runtime_key = NEW.id)
BEGIN
    SELECT RAISE(ABORT, 'storage key belongs to a project');
END;
-- +goose StatementEnd

DROP TRIGGER remove_bot_tool_models;
-- +goose StatementBegin
CREATE TRIGGER delete_bot_profile AFTER DELETE ON bots
WHEN NOT EXISTS (SELECT 1 FROM project_storage WHERE storage_key = OLD.id)
BEGIN
    DELETE FROM bot_tool_models WHERE bot_id = OLD.id;
    DELETE FROM execution_profiles WHERE id = OLD.id;
END;
-- +goose StatementEnd

CREATE VIEW active_profiles AS
SELECT * FROM bots UNION ALL
SELECT e.* FROM execution_profiles e JOIN project_storage r ON r.storage_key = e.id;

-- +goose Down
-- Older builds would expose the retained profile as a Bot and lose the
-- admission fence. Roll back only before the first conversion request.
CREATE TABLE conversion_downgrade_guard (
    in_use INTEGER NOT NULL CONSTRAINT project_conversion_requires_current_schema CHECK (in_use = 0)
) STRICT;
INSERT INTO conversion_downgrade_guard
SELECT EXISTS (SELECT 1 FROM project_conversions) OR EXISTS (SELECT 1 FROM project_storage);
DROP TABLE conversion_downgrade_guard;

DROP INDEX sessions_fork_source;
DROP VIEW active_profiles;
DROP TRIGGER delete_bot_profile;
-- +goose StatementBegin
CREATE TRIGGER remove_bot_tool_models AFTER DELETE ON execution_profiles BEGIN
    DELETE FROM bot_tool_models WHERE bot_id = OLD.id;
END;
-- +goose StatementEnd
DROP TRIGGER reserve_project_storage;
DROP TRIGGER hold_conversion_inputs;
DROP TRIGGER pass_conversion_answers;
DROP TRIGGER finish_conversion_input;
DROP TABLE conversion_inputs;
DROP TRIGGER settle_conversion_send;
DROP TABLE conversion_sends;
DROP TRIGGER release_converted_task;
DROP TABLE converted_tasks;
DROP TRIGGER inherit_session_storage;
DROP TRIGGER register_delegation_domain;
DROP TABLE conversation_profiles;
DROP TABLE session_storage;
DROP TRIGGER snapshot_runtime_plugins;
DROP TRIGGER revoke_runtime_plugin;
DROP VIEW runtime_plugin_tools;
DROP TABLE runtime_plugin_grants;
DROP TABLE runtime_vault;
DROP TABLE runtime_tool_models;
DROP TABLE runtime_mcp;
DROP TABLE project_runtimes;
DROP TRIGGER register_execution_domain;
DROP TABLE execution_domains;
DROP TRIGGER require_session_identity;
DROP TRIGGER switch_converted_channel;
DROP VIEW bot_channel_addresses;
CREATE VIEW bot_channel_addresses AS
SELECT a.id, c.bot_id, a.platform, a.account_id, a.peer, c.id AS channel_id, c.version, c.target_session_id
FROM configured_channel_addresses a JOIN channel_destinations c
ON c.id=a.channel_id AND c.platform=a.platform WHERE c.project_id IS NULL;
DROP TABLE project_storage;
DROP TABLE project_conversions;
DROP TRIGGER sync_notification_target;
DROP TRIGGER set_notification_target;
DROP TRIGGER create_execution_profile;
UPDATE execution_profiles AS e SET
    (name, model_provider, model_id, instructions, created_at, fallback_provider, fallback_model_id,
     context_window, primary_notification_target, thinking_level, avatar) =
    (SELECT name, model_provider, model_id, instructions, created_at, fallback_provider, fallback_model_id,
     context_window, primary_notification_target, thinking_level, avatar FROM bots WHERE id = e.id)
WHERE EXISTS (SELECT 1 FROM bots WHERE id = e.id);
DROP VIEW channel_destinations;
CREATE VIEW channel_destinations AS
SELECT c.*, m.bot_id, m.project_id, coalesce(p.name,b.name) AS name
FROM channels c JOIN main_sessions m ON m.id=c.target_session_id
JOIN execution_profiles b ON b.id=m.bot_id LEFT JOIN projects p ON p.id=m.project_id;
DROP TABLE bots;
ALTER TABLE execution_profiles RENAME TO bots;

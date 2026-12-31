-- +goose Up
-- Preserve the existing transport addresses, including inbound webhook paths.
-- The bot_id columns in transport tables now store the platform address.
-- SQLite requires a table rebuild to remove their foreign keys to bots.
DROP INDEX channel_webhook_handled_received_at;
DROP INDEX outbox_messages_source;
DROP INDEX outbox_files_submission;
DROP INDEX outbox_files_outbox;
DROP VIEW outbox_delivery_diagnostics;
DROP TRIGGER release_outbox_files;
DROP TRIGGER finish_outbox_command;
DROP INDEX outbox_messages_session;
DROP INDEX channel_command_delivery;
DROP INDEX telegram_album_collect;
DROP INDEX telegram_effects_source;
DROP INDEX telegram_managed_setups_bot;
DROP INDEX channel_webhook_pending;
DROP INDEX outbox_messages_pending;
DROP TRIGGER revoke_deleted_telegram_albums;
DROP TRIGGER revoke_changed_telegram_albums;
DROP TRIGGER discard_deleted_telegram_effects;
DROP TRIGGER discard_revoked_telegram_effects;
DROP TRIGGER telegram_managed_settings_insert;
DROP TRIGGER telegram_managed_settings_update;
DROP TRIGGER telegram_managed_settings_delete;
DROP TRIGGER cancel_telegram_outbox_on_update;
DROP TRIGGER cancel_telegram_outbox_on_delete;
DROP TRIGGER cancel_feishu_outbox_on_update;
DROP TRIGGER cancel_feishu_outbox_on_delete;
DROP TRIGGER cancel_wechat_outbox_on_update;
DROP TRIGGER cancel_wechat_outbox_on_delete;
DROP TRIGGER fail_unpaired_outbox;
DROP INDEX channel_commands_ingress;
DROP INDEX task_notice_progress;
DROP INDEX outbox_messages_web_session;
DROP VIEW configured_channel_addresses;
DROP TRIGGER cancel_unpaired_channel_work;
DROP VIEW cancel_unpaired_channel_work;
DROP TRIGGER bot_notification_target_update;
DROP TRIGGER automation_notification_target_insert;
DROP TRIGGER automation_notification_target_update;

ALTER TABLE telegram_settings RENAME TO old_telegram_settings;
CREATE TABLE telegram_settings (
    bot_id TEXT PRIMARY KEY,
    token TEXT NOT NULL UNIQUE,
    allowed_users TEXT NOT NULL,
    pairing_code TEXT NOT NULL DEFAULT '',
    pairing_expires INTEGER NOT NULL DEFAULT 0,
    retry_at INTEGER NOT NULL DEFAULT 0,
    options TEXT NOT NULL DEFAULT '{}',
    webhook_url TEXT NOT NULL DEFAULT '',
    webhook_secret TEXT NOT NULL DEFAULT ''
) STRICT;
INSERT INTO telegram_settings (
    rowid, bot_id, token, allowed_users, pairing_code, pairing_expires, retry_at, options, webhook_url,
    webhook_secret
) SELECT
    rowid, *
FROM old_telegram_settings;

ALTER TABLE wechat_settings RENAME TO old_wechat_settings;
CREATE TABLE "wechat_settings" (
    bot_id TEXT PRIMARY KEY,
    token TEXT NOT NULL,
    base_url TEXT NOT NULL,
    wechat_bot_id TEXT NOT NULL UNIQUE,
    owner TEXT NOT NULL
) STRICT;
INSERT INTO wechat_settings (
    rowid, bot_id, token, base_url, wechat_bot_id, owner
) SELECT
    rowid, *
FROM old_wechat_settings;

ALTER TABLE feishu_settings RENAME TO old_feishu_settings;
CREATE TABLE "feishu_settings" (
    bot_id TEXT PRIMARY KEY,
    app_id TEXT NOT NULL UNIQUE,
    app_secret TEXT NOT NULL,
    brand TEXT NOT NULL CHECK (brand IN ('feishu', 'lark')),
    owner_id TEXT NOT NULL DEFAULT '',
    pairing_code TEXT NOT NULL DEFAULT '',
    pairing_expires_at INTEGER NOT NULL DEFAULT 0,
    reactions INTEGER CHECK (reactions IN (0, 1)),
    verification_token TEXT NOT NULL DEFAULT '',
    encrypt_key TEXT NOT NULL DEFAULT ''
) STRICT;
INSERT INTO feishu_settings (
    rowid, bot_id, app_id, app_secret, brand, owner_id, pairing_code, pairing_expires_at, reactions,
    verification_token, encrypt_key
) SELECT
    rowid, *
FROM old_feishu_settings;

ALTER TABLE channel_commands RENAME TO old_channel_commands;
CREATE TABLE channel_commands (
    bot_id TEXT NOT NULL,
    source_key TEXT PRIMARY KEY,
    peer TEXT NOT NULL,
    channel_key TEXT NOT NULL,
    command TEXT NOT NULL,
    answer TEXT NOT NULL DEFAULT '',
    completed INTEGER NOT NULL DEFAULT 0,
    delivered_at INTEGER,
    channel_context TEXT NOT NULL DEFAULT '{}',
    received_at INTEGER NOT NULL DEFAULT 0
) STRICT;
INSERT INTO channel_commands (
    rowid, bot_id, source_key, peer, channel_key, command, answer, completed, delivered_at,
    channel_context, received_at
) SELECT
    rowid, *
FROM old_channel_commands;

ALTER TABLE question_messages RENAME TO old_question_messages;
CREATE TABLE "question_messages" (
    bot_id TEXT NOT NULL,
    peer TEXT NOT NULL,
    remote_id TEXT NOT NULL,
    question_id TEXT NOT NULL REFERENCES questions (id),
    PRIMARY KEY (bot_id, peer, remote_id)
) STRICT, WITHOUT ROWID;
INSERT INTO question_messages SELECT * FROM old_question_messages;

ALTER TABLE telegram_album_members RENAME TO old_telegram_album_members;
CREATE TABLE telegram_album_members (
    source_key TEXT PRIMARY KEY,
    bot_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    sender_id TEXT NOT NULL,
    peer TEXT NOT NULL,
    group_key TEXT NOT NULL,
    input_json TEXT NOT NULL,
    received_at INTEGER NOT NULL,
    batch_source TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL DEFAULT 'collecting' CHECK (state IN ('collecting', 'sealed', 'transferred', 'discarded'))
) STRICT;
INSERT INTO telegram_album_members (
    rowid, source_key, bot_id, account_id, sender_id, peer, group_key, input_json, received_at,
    batch_source, state
) SELECT
    rowid, *
FROM old_telegram_album_members;

ALTER TABLE telegram_effects RENAME TO old_telegram_effects;
CREATE TABLE telegram_effects (
    operation_key TEXT PRIMARY KEY,
    bot_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    sender_id TEXT NOT NULL,
    peer TEXT NOT NULL,
    source_key TEXT NOT NULL,
    kind TEXT NOT NULL,
    input_json TEXT NOT NULL DEFAULT '{}',
    state TEXT NOT NULL CHECK (state IN ('ready', 'processing', 'done', 'failed', 'unknown', 'discarded')),
    text TEXT NOT NULL DEFAULT '',
    body BLOB CHECK (length(body) <= 20971520),
    name TEXT NOT NULL DEFAULT '',
    result_json TEXT NOT NULL DEFAULT '{}',
    error TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
) STRICT;
INSERT INTO telegram_effects (
    rowid, operation_key, bot_id, account_id, sender_id, peer, source_key, kind, input_json, state,
    text, body, name, result_json, error, created_at
) SELECT
    rowid, *
FROM old_telegram_effects;

ALTER TABLE telegram_managed_setups RENAME TO old_telegram_managed_setups;
CREATE TABLE telegram_managed_setups (
    id TEXT PRIMARY KEY,
    bot_id TEXT NOT NULL,
    manager_id INTEGER NOT NULL,
    username TEXT NOT NULL UNIQUE,
    expires_at INTEGER NOT NULL,
    owner_id INTEGER NOT NULL DEFAULT 0,
    telegram_bot_id INTEGER UNIQUE,
    state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'connected', 'failed', 'canceled'))
) STRICT;
INSERT INTO telegram_managed_setups (
    rowid, id, bot_id, manager_id, username, expires_at, owner_id, telegram_bot_id, state
) SELECT
    rowid, *
FROM old_telegram_managed_setups;

ALTER TABLE channel_webhook_queue RENAME TO old_channel_webhook_queue;
CREATE TABLE "channel_webhook_queue" (
    id INTEGER PRIMARY KEY,
    platform TEXT NOT NULL,
    account TEXT NOT NULL,
    event_id TEXT NOT NULL,
    bot_id TEXT NOT NULL,
    received_at INTEGER NOT NULL,
    payload BLOB,
    UNIQUE (platform, account, event_id)
) STRICT;
INSERT INTO channel_webhook_queue SELECT * FROM old_channel_webhook_queue;

ALTER TABLE telegram_callbacks RENAME TO old_telegram_callbacks;
CREATE TABLE "telegram_callbacks" (
    id TEXT PRIMARY KEY,
    bot_id TEXT NOT NULL,
    source_id TEXT NOT NULL,
    ordinal INTEGER NOT NULL,
    peer TEXT NOT NULL,
    channel_context TEXT NOT NULL,
    session_id INTEGER NOT NULL REFERENCES "sessions"(id) ON DELETE CASCADE,
    execution_id INTEGER NOT NULL,
    context_revision TEXT NOT NULL,
    label TEXT NOT NULL,
    object_id TEXT NOT NULL,
    action TEXT NOT NULL,
    message_id TEXT NOT NULL DEFAULT '',
    expires_at INTEGER NOT NULL,
    consumed_at INTEGER,
    UNIQUE(source_id, ordinal)
) STRICT;
INSERT INTO telegram_callbacks (
    rowid, id, bot_id, source_id, ordinal, peer, channel_context, session_id, execution_id,
    context_revision, label, object_id, action, message_id, expires_at, consumed_at
) SELECT
    rowid, *
FROM old_telegram_callbacks;

ALTER TABLE outbox_messages RENAME TO old_outbox_messages;
CREATE TABLE "outbox_messages" (
    id TEXT PRIMARY KEY,
    event_id TEXT NOT NULL,
    bot_id TEXT NOT NULL,
    session_id INTEGER NOT NULL REFERENCES "sessions" (id),
    source_submission_id TEXT REFERENCES submissions (id),
    kind TEXT NOT NULL CHECK (kind IN ('reply', 'proactive', 'question', 'automation', 'file', 'control', 'feedback')),
    peer TEXT NOT NULL CHECK (instr(peer, ':') > 1 AND instr(peer, ':') < length(peer)),
    channel TEXT GENERATED ALWAYS AS (CASE WHEN instr(peer, ':') > 0 THEN substr(peer, 1, instr(peer, ':') - 1) ELSE '' END) STORED,
    target TEXT GENERATED ALWAYS AS (CASE WHEN instr(peer, ':') > 0 THEN substr(peer, instr(peer, ':') + 1) ELSE '' END) STORED,
    channel_context TEXT NOT NULL DEFAULT '{}',
    topic_key TEXT NOT NULL DEFAULT '',
    body TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL DEFAULT '',
    rendered_message TEXT NOT NULL DEFAULT '',
    remote_ids TEXT NOT NULL DEFAULT '[]',
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sent', 'superseded', 'failed')),
    retry_at INTEGER NOT NULL DEFAULT 0,
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    error TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    delivered_at INTEGER,
    deliver_after INTEGER NOT NULL DEFAULT 0,
    UNIQUE (event_id, channel, target)
) STRICT;
INSERT INTO outbox_messages (
    rowid, id, event_id, bot_id, session_id, source_submission_id, kind, peer, channel_context,
    topic_key, body, reason, rendered_message, remote_ids, status, retry_at, attempts, error,
    created_at, delivered_at, deliver_after
) SELECT
    rowid, id, event_id, bot_id, session_id, source_submission_id, kind, peer, channel_context,
    topic_key, body, reason, rendered_message, remote_ids, status, retry_at, attempts, error,
    created_at, delivered_at, deliver_after
FROM old_outbox_messages;

ALTER TABLE outbox_files RENAME TO old_outbox_files;
CREATE TABLE "outbox_files" (
    id TEXT PRIMARY KEY,
    bot_id TEXT NOT NULL,
    operation_key TEXT NOT NULL,
    submission_id TEXT REFERENCES submissions (id) ON DELETE CASCADE,
    outbox_id TEXT REFERENCES "outbox_messages" (id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    mime_type TEXT NOT NULL,
    body BLOB NOT NULL CHECK (length(body) <= 20971520),
    artifact_id TEXT,
    artifact_version INTEGER,
    UNIQUE (bot_id, operation_key)
) STRICT;
INSERT INTO outbox_files (
    rowid, id, bot_id, operation_key, submission_id, outbox_id, name, mime_type, body, artifact_id,
    artifact_version
) SELECT
    rowid, *
FROM old_outbox_files;
DROP TABLE old_outbox_files;
DROP TABLE old_outbox_messages;
DROP TABLE old_telegram_callbacks;
DROP TABLE old_channel_webhook_queue;
DROP TABLE old_telegram_managed_setups;
DROP TABLE old_telegram_effects;
DROP TABLE old_telegram_album_members;
DROP TABLE old_question_messages;
DROP TABLE old_channel_commands;
DROP TABLE old_feishu_settings;
DROP TABLE old_wechat_settings;
DROP TABLE old_telegram_settings;
CREATE VIEW main_sessions AS
SELECT s.id, s.bot_id, s.project_id FROM sessions s
WHERE s.parent_id IS NULL AND s.forked_from IS NULL
  AND NOT EXISTS (SELECT 1 FROM task_sessions WHERE session_id = s.id)
  AND NOT EXISTS (SELECT 1 FROM tasks WHERE responsible_session_id = s.id)
  AND NOT EXISTS (SELECT 1 FROM automation_runs WHERE session_id = s.id)
  AND ((s.project_id IS NULL AND s.channel_key = 'main')
    OR (s.bot_id = 'coordinator' AND s.channel_key = 'project:' || s.project_id
        AND EXISTS (SELECT 1 FROM projects p WHERE p.id = s.project_id AND p.main_session_id = s.id)));


CREATE TABLE channels (
    id TEXT PRIMARY KEY,
    platform TEXT NOT NULL CHECK(platform IN ('telegram','feishu','wechat')),
    address TEXT NOT NULL,
    target_session_id INTEGER NOT NULL REFERENCES sessions(id),
    version INTEGER NOT NULL DEFAULT 0,
    changed_at INTEGER NOT NULL DEFAULT 0,
    UNIQUE (platform, address)
) STRICT;

CREATE INDEX channels_destination ON channels(target_session_id);

-- Public account identifiers. The Telegram token suffix never leaves settings.
CREATE VIEW channel_accounts AS
SELECT 'telegram' AS platform, bot_id AS address, substr(token,1,instr(token,':')-1) AS account_id FROM telegram_settings
UNION ALL SELECT 'wechat',bot_id,wechat_bot_id FROM wechat_settings
UNION ALL SELECT 'feishu',bot_id,app_id FROM feishu_settings;

-- Allocate above the watermark even if the last Session was deleted.
WITH configured AS (
    SELECT address AS bot_id FROM channel_accounts UNION SELECT bot_id FROM telegram_managed_setups
)
INSERT INTO sessions(id,bot_id,channel_key,title,created_at)
SELECT w.last_id + row_number() OVER (ORDER BY b.id), b.id, 'main', b.name, b.created_at
FROM bots b JOIN configured c ON c.bot_id=b.id CROSS JOIN session_id_watermark w
WHERE NOT EXISTS (SELECT 1 FROM sessions WHERE bot_id=b.id AND channel_key='main');

-- Only actual accounts and pending registrations get a binding on upgrade.
INSERT INTO channels(id, platform, address, target_session_id)
SELECT m.id || '.' || lower(hex(randomblob(16))), a.platform, a.address, m.id
FROM (SELECT platform,address FROM channel_accounts
      UNION SELECT 'telegram',bot_id FROM telegram_managed_setups) a
JOIN main_sessions m ON m.bot_id=a.address AND m.project_id IS NULL;

CREATE VIEW channel_destinations AS
SELECT c.*, m.bot_id, m.project_id, coalesce(p.name,b.name) AS name
FROM channels c JOIN main_sessions m ON m.id=c.target_session_id
JOIN bots b ON b.id=m.bot_id LEFT JOIN projects p ON p.id=m.project_id;

CREATE INDEX channel_webhook_handled_received_at ON "channel_webhook_queue"(received_at) WHERE payload IS NULL;
CREATE INDEX outbox_messages_source ON outbox_messages (source_submission_id) WHERE source_submission_id IS NOT NULL;
CREATE INDEX outbox_files_submission ON outbox_files (submission_id) WHERE submission_id IS NOT NULL;
CREATE UNIQUE INDEX outbox_files_outbox ON outbox_files (outbox_id) WHERE outbox_id IS NOT NULL;
CREATE VIEW outbox_delivery_diagnostics AS
SELECT o.id, o.source_submission_id, o.peer, o.remote_ids,
    CASE
        WHEN o.peer <> '' AND EXISTS (
            SELECT 1 FROM json_each(o.remote_ids) r WHERE coalesce(r.value ->> 'id', '') <> ''
        ) THEN 'platform_confirmed'
        WHEN o.status = 'failed' THEN 'revoked_or_skipped_unconfirmed'
        ELSE 'unconfirmed'
    END AS disposition
FROM outbox_messages o;
-- +goose StatementBegin
CREATE TRIGGER release_outbox_files AFTER UPDATE OF status ON outbox_messages
WHEN NEW.status != 'pending'
BEGIN DELETE FROM outbox_files WHERE outbox_id = NEW.id; END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER finish_outbox_command AFTER UPDATE OF status ON outbox_messages
WHEN NEW.kind IN ('control', 'feedback') AND NEW.status IN ('sent', 'failed')
BEGIN
    UPDATE channel_commands SET delivered_at = coalesce(NEW.delivered_at, unixepoch() * 1000),
        answer = CASE WHEN NEW.kind = 'feedback' THEN '' ELSE answer END
    WHERE source_key = NEW.id;
    UPDATE outbox_messages SET rendered_message = '' WHERE id = NEW.id AND NEW.kind = 'feedback';
END;
-- +goose StatementEnd
CREATE INDEX outbox_messages_session ON outbox_messages (session_id, created_at DESC);
CREATE INDEX channel_command_delivery ON channel_commands (bot_id, completed, delivered_at);
CREATE INDEX telegram_album_collect ON telegram_album_members(bot_id, state, group_key, batch_source);
CREATE INDEX telegram_effects_source ON telegram_effects(bot_id, source_key);
CREATE INDEX telegram_managed_setups_bot ON telegram_managed_setups(bot_id, expires_at);
CREATE INDEX channel_webhook_pending ON "channel_webhook_queue"(bot_id, platform, account, id) WHERE payload IS NOT NULL;
CREATE INDEX outbox_messages_pending ON outbox_messages (bot_id, channel, peer) WHERE status = 'pending';
-- +goose StatementBegin
CREATE TRIGGER revoke_deleted_telegram_albums BEFORE DELETE ON telegram_settings
BEGIN
    UPDATE telegram_album_members SET state = 'discarded'
    WHERE bot_id = OLD.bot_id AND state IN ('collecting', 'sealed');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER revoke_changed_telegram_albums AFTER UPDATE OF token, allowed_users ON telegram_settings
BEGIN
    UPDATE telegram_album_members SET state = 'discarded'
    WHERE bot_id = NEW.bot_id AND state IN ('collecting', 'sealed')
      AND (account_id <> substr(NEW.token, 1, instr(NEW.token, ':') - 1)
        OR instr(',' || replace(NEW.allowed_users, ' ', '') || ',', ',' || sender_id || ',') = 0);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER discard_deleted_telegram_effects BEFORE DELETE ON telegram_settings
BEGIN
    UPDATE telegram_effects SET state='discarded', body=NULL
    WHERE bot_id=OLD.bot_id AND (state IN ('ready','processing','unknown') OR input_json<>'{}' OR body IS NOT NULL);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER discard_revoked_telegram_effects AFTER UPDATE OF token, allowed_users ON telegram_settings
BEGIN
    UPDATE telegram_effects SET state='discarded', body=NULL
    WHERE bot_id=NEW.bot_id AND (state IN ('ready','processing','unknown') OR input_json<>'{}' OR body IS NOT NULL)
      AND (account_id<>substr(NEW.token,1,instr(NEW.token,':')-1)
        OR instr(','||replace(NEW.allowed_users,' ','')||',',','||sender_id||',')=0);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER telegram_managed_settings_insert AFTER INSERT ON telegram_settings BEGIN
    UPDATE telegram_managed_setups SET state = 'canceled' WHERE bot_id = NEW.bot_id AND state = 'pending';
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER telegram_managed_settings_update AFTER UPDATE OF token, allowed_users, options ON telegram_settings BEGIN
    UPDATE telegram_managed_setups SET state = 'canceled' WHERE bot_id = NEW.bot_id AND state = 'pending';
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER telegram_managed_settings_delete AFTER DELETE ON telegram_settings BEGIN
    UPDATE telegram_managed_setups SET state = 'canceled' WHERE bot_id = OLD.bot_id AND state = 'pending';
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER cancel_telegram_outbox_on_update AFTER UPDATE OF token, allowed_users ON telegram_settings
BEGIN INSERT INTO cancel_unpaired_channel_work VALUES (NEW.bot_id, 'telegram'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER cancel_telegram_outbox_on_delete AFTER DELETE ON telegram_settings
BEGIN INSERT INTO cancel_unpaired_channel_work VALUES (OLD.bot_id, 'telegram'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER cancel_feishu_outbox_on_update AFTER UPDATE OF app_id, owner_id ON feishu_settings
BEGIN INSERT INTO cancel_unpaired_channel_work VALUES (NEW.bot_id, 'feishu'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER cancel_feishu_outbox_on_delete AFTER DELETE ON feishu_settings
BEGIN INSERT INTO cancel_unpaired_channel_work VALUES (OLD.bot_id, 'feishu'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER cancel_wechat_outbox_on_update AFTER UPDATE OF wechat_bot_id, owner ON wechat_settings
BEGIN INSERT INTO cancel_unpaired_channel_work VALUES (NEW.bot_id, 'wechat'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER cancel_wechat_outbox_on_delete AFTER DELETE ON wechat_settings
BEGIN INSERT INTO cancel_unpaired_channel_work VALUES (OLD.bot_id, 'wechat'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER fail_unpaired_outbox AFTER INSERT ON outbox_messages
WHEN NEW.status = 'pending' AND NEW.peer <> '' AND NOT EXISTS (
    SELECT 1 FROM configured_channel_addresses a
    WHERE a.bot_id = NEW.bot_id AND a.platform = NEW.channel
      AND a.account_id = NEW.channel_context ->> 'accountId'
      AND a.peer = CASE WHEN NEW.channel = 'telegram'
          THEN coalesce('telegram:' || nullif(NEW.channel_context ->> 'senderId', ''), NEW.peer)
          ELSE NEW.peer END
)
BEGIN
    UPDATE outbox_messages SET status = 'failed', error = 'channel is not paired' WHERE id = NEW.id;
END;
-- +goose StatementEnd
CREATE INDEX channel_commands_ingress ON channel_commands (bot_id, received_at) WHERE completed = 1 AND received_at > 0;
CREATE INDEX task_notice_progress ON outbox_messages(topic_key) WHERE status = 'pending' AND rendered_message = '';
CREATE INDEX outbox_messages_web_session ON outbox_messages (session_id) WHERE channel = 'web';
CREATE VIEW configured_channel_addresses AS
SELECT s.bot_id, 'telegram' AS platform, substr(s.token, 1, instr(s.token, ':') - 1) AS account_id,
       'telegram:' || CAST(u.value AS INTEGER) AS peer,
       substr(s.token, 1, instr(s.token, ':') - 1) || '/telegram:' || CAST(u.value AS INTEGER) AS id
FROM telegram_settings s, json_each('[' || replace(json_quote(replace(s.allowed_users, ' ', '')), ',', '","') || ']') u
WHERE CAST(u.value AS INTEGER) > 0 AND CAST(CAST(u.value AS INTEGER) AS TEXT) = u.value
UNION ALL
SELECT bot_id, 'feishu', app_id, 'feishu:' || owner_id, app_id || '/feishu:' || owner_id
FROM feishu_settings WHERE owner_id <> ''
UNION ALL
SELECT bot_id, 'wechat', wechat_bot_id, 'wechat:' || owner, wechat_bot_id || '/wechat:' || owner
FROM wechat_settings WHERE owner <> '';
CREATE VIEW bot_channel_addresses AS
SELECT a.id, c.bot_id, a.platform, a.account_id, a.peer, c.address, c.version, c.target_session_id
FROM configured_channel_addresses a JOIN channel_destinations c
ON c.address=a.bot_id AND c.platform=a.platform WHERE c.project_id IS NULL;
CREATE VIEW cancel_unpaired_channel_work AS SELECT bot_id, platform FROM configured_channel_addresses WHERE 0;
-- +goose StatementBegin
CREATE TRIGGER bot_notification_target_update BEFORE UPDATE OF primary_notification_target ON bots
WHEN NEW.primary_notification_target IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM bot_channel_addresses a WHERE a.bot_id = NEW.id AND a.id = NEW.primary_notification_target
)
BEGIN SELECT RAISE(ABORT, 'notification target is not paired for this bot'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER automation_notification_target_insert BEFORE INSERT ON automations
WHEN NEW.notification_target IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM bot_channel_addresses a WHERE a.bot_id = NEW.bot_id AND a.id = NEW.notification_target
)
BEGIN SELECT RAISE(ABORT, 'notification target is not paired for this bot'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER automation_notification_target_update BEFORE UPDATE OF notification_target, bot_id ON automations
WHEN NEW.notification_target IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM bot_channel_addresses a WHERE a.bot_id = NEW.bot_id AND a.id = NEW.notification_target
)
BEGIN SELECT RAISE(ABORT, 'notification target is not paired for this bot'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER cancel_unpaired_channel_work INSTEAD OF INSERT ON cancel_unpaired_channel_work
BEGIN
    UPDATE outbox_messages SET status = 'failed', error = 'channel is not paired', retry_at = 0
    WHERE bot_id = NEW.bot_id AND channel = NEW.platform AND status = 'pending' AND NOT EXISTS (
        SELECT 1 FROM configured_channel_addresses a
        WHERE a.bot_id = NEW.bot_id AND a.platform = NEW.platform
          AND a.account_id = outbox_messages.channel_context ->> 'accountId'
          AND a.peer = CASE WHEN NEW.platform = 'telegram'
              THEN coalesce('telegram:' || nullif(outbox_messages.channel_context ->> 'senderId', ''), outbox_messages.peer)
              ELSE outbox_messages.peer END
    );
    UPDATE channel_commands SET delivered_at = unixepoch() * 1000, answer = ''
    WHERE bot_id = NEW.bot_id AND peer LIKE NEW.platform || ':%' AND delivered_at IS NULL AND NOT EXISTS (
        SELECT 1 FROM configured_channel_addresses a
        WHERE a.bot_id = NEW.bot_id AND a.platform = NEW.platform
          AND a.account_id = channel_commands.channel_context ->> 'accountId'
          AND a.peer = CASE WHEN NEW.platform = 'telegram'
              THEN coalesce('telegram:' || nullif(channel_commands.channel_context ->> 'senderId', ''), channel_commands.peer)
              ELSE channel_commands.peer END
    );
    DELETE FROM telegram_callbacks
    WHERE NEW.platform = 'telegram' AND bot_id = NEW.bot_id AND consumed_at IS NULL AND NOT EXISTS (
        SELECT 1 FROM configured_channel_addresses a
        WHERE a.bot_id = NEW.bot_id AND a.platform = 'telegram'
          AND a.account_id = telegram_callbacks.channel_context ->> 'accountId'
          AND a.peer = 'telegram:' || (telegram_callbacks.channel_context ->> 'senderId')
    );
    UPDATE automations SET notification_route = 'none', notification_target = NULL
    WHERE notification_target IS NOT NULL
      AND notification_target LIKE '%/' || NEW.platform || ':%'
      AND NOT EXISTS (
          SELECT 1 FROM bot_channel_addresses a
          WHERE a.bot_id = automations.bot_id AND a.id = automations.notification_target
      );
    UPDATE bots SET primary_notification_target = NULL
    WHERE primary_notification_target IS NOT NULL
      AND primary_notification_target LIKE '%/' || NEW.platform || ':%'
      AND NOT EXISTS (
          SELECT 1 FROM bot_channel_addresses a
          WHERE a.bot_id = bots.id AND a.id = bots.primary_notification_target
      );
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER switch_channel_target AFTER UPDATE OF target_session_id ON channels WHEN NEW.version <> OLD.version
BEGIN
    UPDATE bots SET primary_notification_target=NULL WHERE id=(SELECT bot_id FROM main_sessions WHERE id=OLD.target_session_id AND project_id IS NULL)
        AND primary_notification_target IN (SELECT id FROM configured_channel_addresses WHERE bot_id=NEW.address AND platform=NEW.platform);
    UPDATE automations SET notification_route='none', notification_target=NULL
        WHERE bot_id=(SELECT bot_id FROM main_sessions WHERE id=OLD.target_session_id AND project_id IS NULL)
        AND notification_target IN (SELECT id FROM configured_channel_addresses WHERE bot_id=NEW.address AND platform=NEW.platform);
    UPDATE telegram_settings SET pairing_code = '', pairing_expires = 0
    WHERE NEW.platform = 'telegram' AND bot_id = NEW.address;
    UPDATE feishu_settings SET pairing_code = '', pairing_expires_at = 0
    WHERE NEW.platform = 'feishu' AND bot_id = NEW.address;
    UPDATE submissions SET channel_revoked = 1
    WHERE origin LIKE NEW.platform || ':%' AND source = 'user' AND channel_revoked = 0
      AND coalesce(json_extract(channel_context, '$.ownerId'),
          (SELECT bot_id FROM sessions WHERE id = session_id)) = NEW.address;
    UPDATE questions SET status = 'dismissed', settled_at = NEW.changed_at
    WHERE status = 'open' AND source_submission_id IN (SELECT id FROM submissions WHERE channel_revoked = 1 AND origin LIKE NEW.platform || ':%' AND coalesce(json_extract(channel_context, '$.ownerId'), (SELECT bot_id FROM sessions WHERE id = session_id)) = NEW.address);
    UPDATE telegram_album_members SET state = 'discarded'
    WHERE NEW.platform = 'telegram' AND bot_id = NEW.address AND state IN ('collecting', 'sealed');
    UPDATE telegram_effects SET state = 'discarded', body = NULL
    WHERE NEW.platform = 'telegram' AND bot_id = NEW.address AND (input_json <> '{}' OR body IS NOT NULL OR state IN ('ready', 'processing'));
    UPDATE telegram_managed_setups SET state = 'canceled' WHERE NEW.platform = 'telegram' AND bot_id = NEW.address AND state = 'pending';
    UPDATE outbox_messages SET status = 'superseded'
    WHERE bot_id = NEW.address AND channel = NEW.platform AND status = 'pending';
    UPDATE channel_commands SET completed = 1, delivered_at = NEW.changed_at, received_at = 0
    WHERE bot_id = NEW.address AND peer LIKE NEW.platform || ':%';
    UPDATE channel_webhook_queue SET payload = NULL
    WHERE bot_id = NEW.address AND platform = NEW.platform AND payload IS NOT NULL;
END;
-- +goose StatementEnd


-- A command can finish intake after a switch revoked earlier receipts.
-- +goose StatementBegin
CREATE TRIGGER reject_late_command AFTER INSERT ON channel_commands
WHEN NOT EXISTS (
    SELECT 1 FROM channel_destinations c WHERE c.address=NEW.bot_id
      AND c.platform=substr(NEW.peer,1,instr(NEW.peer,':')-1)
      AND c.version=coalesce(NEW.channel_context ->> 'bindingVersion',0)
      AND c.target_session_id=coalesce(NEW.channel_context ->> 'targetId',c.target_session_id)
)
BEGIN
    UPDATE channel_commands SET completed=1, delivered_at=unixepoch()*1000, received_at=0, answer=''
    WHERE source_key=NEW.source_key;
END;
-- +goose StatementEnd

-- Keep the digest after deletion so the same account cannot replay an input on another Bot.
CREATE TABLE channel_receipts (
    source_hash BLOB PRIMARY KEY,
    bot_id TEXT,
    platform TEXT NOT NULL,
    version INTEGER NOT NULL
) STRICT;

-- Legacy sources belong to Bot Main at version zero. Album members and
-- speech inputs can have a durable receipt before a submission exists.
CREATE VIEW legacy_channel_receipts AS
WITH legacy(source_key,bot_id) AS (
    SELECT s.source_key, c.bot_id FROM submissions s JOIN sessions c ON c.id = s.session_id
    WHERE s.source_key IS NOT NULL AND s.source = 'user'
    UNION ALL SELECT source_key, bot_id FROM channel_commands
    UNION ALL SELECT source_key, bot_id FROM telegram_album_members
    UNION ALL SELECT source_key, bot_id FROM telegram_effects WHERE kind = 'stt'
), sources AS (
    SELECT source_key,bot_id,substr(source_key,1,instr(source_key,':')-1) AS platform
    FROM legacy
    WHERE source_key GLOB 'telegram:?*:?*' OR source_key GLOB 'feishu:?*:?*' OR source_key GLOB 'wechat:?*:?*'
)
SELECT dex_channel_source_hash(s.source_key) AS source_hash,c.address AS bot_id,s.platform,0 AS version
FROM sources s LEFT JOIN channels c ON c.address=s.bot_id AND c.platform=s.platform;

-- An unconfigured legacy account has no owner. Keep its digest to block replay.
INSERT INTO channel_receipts(source_hash, bot_id, platform, version)
SELECT * FROM legacy_channel_receipts WHERE true
ON CONFLICT(source_hash) DO NOTHING;


-- +goose StatementBegin
CREATE TRIGGER delete_channel BEFORE DELETE ON channels
BEGIN
    DELETE FROM wechat_runtime WHERE OLD.platform='wechat' AND (bot_id,owner) IN
        (SELECT wechat_bot_id,owner FROM wechat_settings WHERE bot_id=OLD.address);
    DELETE FROM wechat_settings WHERE OLD.platform='wechat' AND bot_id=OLD.address;
    DELETE FROM feishu_settings WHERE OLD.platform='feishu' AND bot_id=OLD.address;
    DELETE FROM telegram_settings WHERE OLD.platform='telegram' AND bot_id=OLD.address;
    DELETE FROM telegram_managed_setups WHERE OLD.platform='telegram' AND bot_id=OLD.address;
    DELETE FROM telegram_album_members WHERE OLD.platform='telegram' AND bot_id=OLD.address;
    DELETE FROM telegram_effects WHERE OLD.platform='telegram' AND bot_id=OLD.address;
    DELETE FROM telegram_callbacks WHERE OLD.platform='telegram' AND bot_id=OLD.address;
    DELETE FROM channel_webhook_queue WHERE platform=OLD.platform AND bot_id=OLD.address;
    DELETE FROM channel_commands WHERE bot_id=OLD.address AND peer LIKE OLD.platform || ':%';
    DELETE FROM question_messages WHERE bot_id=OLD.address AND peer LIKE OLD.platform || ':%';
    DELETE FROM outbox_messages WHERE bot_id=OLD.address AND channel=OLD.platform;
    UPDATE channel_receipts SET bot_id=NULL WHERE bot_id=OLD.address AND platform=OLD.platform;
END;
-- +goose StatementEnd

-- +goose Down
-- Downgrading erases binding versions and any receipts without a legacy source.
-- Either loss could reactivate an old button or admit a duplicate message.
CREATE TABLE channel_rollback_guard (changed INTEGER CHECK (changed=0)) STRICT;
INSERT INTO channel_rollback_guard SELECT EXISTS (
    SELECT 1 FROM channels c LEFT JOIN main_sessions m ON m.id=c.target_session_id
    WHERE c.version<>0 OR m.id IS NULL OR m.project_id IS NOT NULL OR c.address<>m.bot_id
) OR EXISTS (
    SELECT source_hash,bot_id,platform,version FROM channel_receipts
    EXCEPT
    SELECT * FROM legacy_channel_receipts
);
DROP TABLE channel_rollback_guard;
DROP VIEW legacy_channel_receipts;
DROP TRIGGER reject_late_command;
DROP TRIGGER cancel_unpaired_channel_work;
DROP TRIGGER automation_notification_target_update;
DROP TRIGGER automation_notification_target_insert;
DROP TRIGGER bot_notification_target_update;
DROP VIEW bot_channel_addresses;
DROP VIEW channel_destinations;
DROP VIEW channel_accounts;
DROP VIEW main_sessions;
DROP TABLE channels;
DROP TABLE channel_receipts;
-- +goose StatementBegin
CREATE TRIGGER bot_notification_target_update BEFORE UPDATE OF primary_notification_target ON bots
WHEN NEW.primary_notification_target IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM configured_channel_addresses a WHERE a.bot_id = NEW.id AND a.id = NEW.primary_notification_target
)
BEGIN SELECT RAISE(ABORT, 'notification target is not paired for this bot'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER automation_notification_target_insert BEFORE INSERT ON automations
WHEN NEW.notification_target IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM configured_channel_addresses a WHERE a.bot_id = NEW.bot_id AND a.id = NEW.notification_target
)
BEGIN SELECT RAISE(ABORT, 'notification target is not paired for this bot'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER automation_notification_target_update BEFORE UPDATE OF notification_target, bot_id ON automations
WHEN NEW.notification_target IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM configured_channel_addresses a WHERE a.bot_id = NEW.bot_id AND a.id = NEW.notification_target
)
BEGIN SELECT RAISE(ABORT, 'notification target is not paired for this bot'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER cancel_unpaired_channel_work INSTEAD OF INSERT ON cancel_unpaired_channel_work
BEGIN
    UPDATE outbox_messages SET status = 'failed', error = 'channel is not paired', retry_at = 0
    WHERE bot_id = NEW.bot_id AND channel = NEW.platform AND status = 'pending' AND NOT EXISTS (
        SELECT 1 FROM configured_channel_addresses a
        WHERE a.bot_id = NEW.bot_id AND a.platform = NEW.platform
          AND a.account_id = outbox_messages.channel_context ->> 'accountId'
          AND a.peer = CASE WHEN NEW.platform = 'telegram'
              THEN coalesce('telegram:' || nullif(outbox_messages.channel_context ->> 'senderId', ''), outbox_messages.peer)
              ELSE outbox_messages.peer END
    );
    UPDATE channel_commands SET delivered_at = unixepoch() * 1000, answer = ''
    WHERE bot_id = NEW.bot_id AND peer LIKE NEW.platform || ':%' AND delivered_at IS NULL AND NOT EXISTS (
        SELECT 1 FROM configured_channel_addresses a
        WHERE a.bot_id = NEW.bot_id AND a.platform = NEW.platform
          AND a.account_id = channel_commands.channel_context ->> 'accountId'
          AND a.peer = CASE WHEN NEW.platform = 'telegram'
              THEN coalesce('telegram:' || nullif(channel_commands.channel_context ->> 'senderId', ''), channel_commands.peer)
              ELSE channel_commands.peer END
    );
    DELETE FROM telegram_callbacks
    WHERE NEW.platform = 'telegram' AND bot_id = NEW.bot_id AND consumed_at IS NULL AND NOT EXISTS (
        SELECT 1 FROM configured_channel_addresses a
        WHERE a.bot_id = NEW.bot_id AND a.platform = 'telegram'
          AND a.account_id = telegram_callbacks.channel_context ->> 'accountId'
          AND a.peer = 'telegram:' || (telegram_callbacks.channel_context ->> 'senderId')
    );
    UPDATE automations SET notification_route = 'none', notification_target = NULL
    WHERE bot_id = NEW.bot_id AND notification_target IS NOT NULL
      AND notification_target LIKE '%/' || NEW.platform || ':%'
      AND NOT EXISTS (
          SELECT 1 FROM configured_channel_addresses a
          WHERE a.bot_id = NEW.bot_id AND a.id = automations.notification_target
      );
    UPDATE bots SET primary_notification_target = NULL
    WHERE id = NEW.bot_id AND primary_notification_target IS NOT NULL
      AND primary_notification_target LIKE '%/' || NEW.platform || ':%'
      AND NOT EXISTS (
          SELECT 1 FROM configured_channel_addresses a
          WHERE a.bot_id = NEW.bot_id AND a.id = bots.primary_notification_target
      );
END;
-- +goose StatementEnd

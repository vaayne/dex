-- +goose Up
-- Remove dependencies before renaming their source tables. Goose runs this in one transaction.
DROP VIEW outbox_delivery_diagnostics;
DROP TRIGGER release_outbox_files;
DROP TRIGGER finish_outbox_command;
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
DROP VIEW configured_channel_addresses;
DROP TRIGGER cancel_unpaired_channel_work;
DROP VIEW cancel_unpaired_channel_work;
DROP TRIGGER bot_notification_target_update;
DROP TRIGGER automation_notification_target_insert;
DROP TRIGGER automation_notification_target_update;

ALTER TABLE outbox_files RENAME TO old_outbox_files;
ALTER TABLE outbox_messages RENAME TO old_outbox_messages;
ALTER TABLE telegram_callbacks RENAME TO old_telegram_callbacks;
ALTER TABLE channel_webhook_queue RENAME TO old_channel_webhook_queue;
ALTER TABLE telegram_managed_setups RENAME TO old_telegram_managed_setups;
ALTER TABLE telegram_effects RENAME TO old_telegram_effects;
ALTER TABLE telegram_album_members RENAME TO old_telegram_album_members;
ALTER TABLE question_messages RENAME TO old_question_messages;
ALTER TABLE channel_commands RENAME TO old_channel_commands;
ALTER TABLE feishu_settings RENAME TO old_feishu_settings;
ALTER TABLE wechat_settings RENAME TO old_wechat_settings;
ALTER TABLE telegram_settings RENAME TO old_telegram_settings;
ALTER TABLE wechat_runtime RENAME TO old_wechat_runtime;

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
    target_session_id INTEGER NOT NULL REFERENCES sessions(id),
    version INTEGER NOT NULL DEFAULT 1 CHECK(version>0),
    changed_at INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX channels_destination ON channels(target_session_id);

CREATE TABLE wechat_runtime (
    channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    owner TEXT NOT NULL,
    cursor TEXT NOT NULL DEFAULT '',
    context_token TEXT NOT NULL DEFAULT '',
    context_message_id TEXT NOT NULL DEFAULT '00000000000000000000',
    pause_until INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (channel_id, owner)
) STRICT;

CREATE TABLE telegram_settings (
    channel_id TEXT PRIMARY KEY REFERENCES channels(id) ON DELETE CASCADE,
    token TEXT NOT NULL UNIQUE,
    allowed_users TEXT NOT NULL,
    pairing_code TEXT NOT NULL DEFAULT '',
    pairing_expires INTEGER NOT NULL DEFAULT 0,
    retry_at INTEGER NOT NULL DEFAULT 0,
    options TEXT NOT NULL DEFAULT '{}',
    webhook_url TEXT NOT NULL DEFAULT '',
    webhook_secret TEXT NOT NULL DEFAULT ''
) STRICT;

CREATE TABLE "wechat_settings" (
    channel_id TEXT PRIMARY KEY REFERENCES channels(id) ON DELETE CASCADE,
    token TEXT NOT NULL,
    base_url TEXT NOT NULL,
    wechat_bot_id TEXT NOT NULL UNIQUE,
    owner TEXT NOT NULL
) STRICT;

CREATE TABLE "feishu_settings" (
    channel_id TEXT PRIMARY KEY REFERENCES channels(id) ON DELETE CASCADE,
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

CREATE TABLE channel_commands (
    channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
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

CREATE TABLE "question_messages" (
    channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    peer TEXT NOT NULL,
    remote_id TEXT NOT NULL,
    question_id TEXT NOT NULL REFERENCES questions (id),
    PRIMARY KEY (channel_id, peer, remote_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE telegram_album_members (
    source_key TEXT PRIMARY KEY,
    channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    account_id TEXT NOT NULL,
    sender_id TEXT NOT NULL,
    peer TEXT NOT NULL,
    group_key TEXT NOT NULL,
    input_json TEXT NOT NULL,
    received_at INTEGER NOT NULL,
    batch_source TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL DEFAULT 'collecting' CHECK (state IN ('collecting', 'sealed', 'transferred', 'discarded'))
) STRICT;

CREATE TABLE telegram_effects (
    operation_key TEXT PRIMARY KEY,
    channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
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

CREATE TABLE telegram_managed_setups (
    id TEXT PRIMARY KEY,
    channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    manager_id INTEGER NOT NULL,
    username TEXT NOT NULL UNIQUE,
    expires_at INTEGER NOT NULL,
    owner_id INTEGER NOT NULL DEFAULT 0,
    telegram_bot_id INTEGER UNIQUE,
    state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'connected', 'failed', 'canceled'))
) STRICT;

CREATE TABLE "channel_webhook_queue" (
    id INTEGER PRIMARY KEY,
    platform TEXT NOT NULL,
    account TEXT NOT NULL,
    event_id TEXT NOT NULL,
    channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    received_at INTEGER NOT NULL,
    payload BLOB,
    UNIQUE (platform, account, event_id)
) STRICT;

CREATE TABLE "telegram_callbacks" (
    id TEXT PRIMARY KEY,
    channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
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

CREATE TABLE "outbox_messages" (
    id TEXT PRIMARY KEY,
    event_id TEXT NOT NULL,
    bot_id TEXT NOT NULL,
    channel_id TEXT NOT NULL DEFAULT '',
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
-- Public account identifiers. The Telegram token suffix never leaves settings.
CREATE VIEW channel_accounts AS
SELECT 'telegram' AS platform, channel_id, substr(token,1,instr(token,':')-1) AS account_id FROM telegram_settings
UNION ALL SELECT 'wechat',channel_id,wechat_bot_id FROM wechat_settings
UNION ALL SELECT 'feishu',channel_id,app_id FROM feishu_settings;

CREATE VIEW channel_destinations AS
SELECT c.*, m.bot_id, m.project_id, coalesce(p.name,b.name) AS name
FROM channels c JOIN main_sessions m ON m.id=c.target_session_id
JOIN bots b ON b.id=m.bot_id LEFT JOIN projects p ON p.id=m.project_id;

-- Keep the digest after deletion so the same account cannot replay an input on another Bot.
CREATE TABLE channel_receipts (
    source_hash BLOB PRIMARY KEY,
    channel_id TEXT REFERENCES channels(id) ON DELETE SET NULL,
    platform TEXT NOT NULL,
    version INTEGER NOT NULL
) STRICT;

-- Provider registrations can outlive the Bot whose name was used in the URL.
CREATE TABLE channel_webhook_paths (
    platform TEXT NOT NULL,
    path TEXT NOT NULL,
    channel_id TEXT NOT NULL UNIQUE REFERENCES channels(id) ON DELETE CASCADE,
    PRIMARY KEY (platform,path)
) STRICT;

-- Use the old key only during this import. Retain detached history without
-- configuring an account or granting it a new pairing.
CREATE TABLE channel_import (
    bot_id TEXT NOT NULL,
    platform TEXT NOT NULL,
    channel_id TEXT NOT NULL UNIQUE DEFAULT (lower(hex(randomblob(16)))),
    route TEXT,
    PRIMARY KEY (bot_id,platform)
) STRICT;

INSERT INTO channel_import(bot_id,platform)
SELECT bot_id,'telegram' FROM old_telegram_settings
UNION SELECT bot_id,'wechat' FROM old_wechat_settings
UNION SELECT bot_id,'feishu' FROM old_feishu_settings
UNION SELECT bot_id,'telegram' FROM old_telegram_managed_setups
UNION SELECT bot_id,'telegram' FROM old_telegram_album_members
UNION SELECT bot_id,'telegram' FROM old_telegram_effects
UNION SELECT bot_id,'telegram' FROM old_telegram_callbacks
UNION SELECT bot_id,platform FROM old_channel_webhook_queue
UNION SELECT bot_id,substr(peer,1,instr(peer,':')-1) FROM old_channel_commands
UNION SELECT bot_id,substr(peer,1,instr(peer,':')-1) FROM old_question_messages
UNION SELECT bot_id,channel FROM old_outbox_messages WHERE channel IN ('telegram','feishu','wechat');

-- Do not reuse the ID of a deleted session.
INSERT INTO sessions(id,bot_id,channel_key,title,created_at)
SELECT w.last_id + row_number() OVER (ORDER BY b.id), b.id, 'main', b.name, b.created_at
FROM bots b CROSS JOIN session_id_watermark w
WHERE EXISTS (SELECT 1 FROM channel_import WHERE bot_id=b.id)
  AND NOT EXISTS (SELECT 1 FROM sessions WHERE bot_id=b.id AND channel_key='main');

-- A missing or ambiguous Main must abort the import.
INSERT INTO channels(id,platform,target_session_id)
SELECT i.channel_id,i.platform,m.id FROM channel_import i
LEFT JOIN main_sessions m ON m.bot_id=i.bot_id AND m.project_id IS NULL;

UPDATE channel_import SET route=json_object('uploadBot',bot_id,'channelId',channel_id,
    'targetId',(SELECT target_session_id FROM channels WHERE id=channel_id),'bindingVersion',1);

INSERT INTO channel_webhook_paths(platform,path,channel_id)
SELECT 'telegram',bot_id,channel_id FROM channel_import JOIN old_telegram_settings USING(bot_id)
WHERE platform='telegram' AND webhook_url<>''
UNION ALL SELECT 'feishu',bot_id,channel_id FROM channel_import JOIN old_feishu_settings USING(bot_id)
WHERE platform='feishu' AND verification_token<>'';

INSERT INTO telegram_settings(
    rowid, channel_id, token, allowed_users, pairing_code, pairing_expires, retry_at, options,
    webhook_url, webhook_secret)
SELECT t.rowid, i.channel_id, t.token, t.allowed_users, t.pairing_code, t.pairing_expires, t.retry_at,
    t.options, t.webhook_url, t.webhook_secret
FROM old_telegram_settings t LEFT JOIN channel_import i ON i.bot_id=t.bot_id AND i.platform='telegram';

INSERT INTO wechat_settings(
    rowid, channel_id, token, base_url, wechat_bot_id, owner)
SELECT t.rowid, i.channel_id, t.token, t.base_url, t.wechat_bot_id, t.owner
FROM old_wechat_settings t LEFT JOIN channel_import i ON i.bot_id=t.bot_id AND i.platform='wechat';

INSERT INTO feishu_settings(
    rowid, channel_id, app_id, app_secret, brand, owner_id, pairing_code, pairing_expires_at,
    reactions, verification_token, encrypt_key)
SELECT t.rowid, i.channel_id, t.app_id, t.app_secret, t.brand, t.owner_id, t.pairing_code,
    t.pairing_expires_at, t.reactions, t.verification_token, t.encrypt_key
FROM old_feishu_settings t LEFT JOIN channel_import i ON i.bot_id=t.bot_id AND i.platform='feishu';

INSERT INTO channel_commands(
    rowid, channel_id, source_key, peer, channel_key, command, answer, completed, delivered_at,
    channel_context, received_at)
SELECT t.rowid, i.channel_id, t.source_key, t.peer, t.channel_key, t.command, t.answer, t.completed,
    t.delivered_at, json_patch(t.channel_context,i.route), t.received_at
FROM old_channel_commands t LEFT JOIN channel_import i ON i.bot_id=t.bot_id AND i.platform=substr(t.peer,1,instr(t.peer,':')-1);

INSERT INTO question_messages(
    channel_id, peer, remote_id, question_id)
SELECT i.channel_id, t.peer, t.remote_id, t.question_id
FROM old_question_messages t LEFT JOIN channel_import i ON i.bot_id=t.bot_id AND i.platform=substr(t.peer,1,instr(t.peer,':')-1);

INSERT INTO telegram_album_members(
    rowid, source_key, channel_id, account_id, sender_id, peer, group_key, input_json, received_at,
    batch_source, state)
SELECT t.rowid, t.source_key, i.channel_id, t.account_id, t.sender_id, t.peer, t.group_key,
    CASE WHEN t.input_json='{}' THEN '{}'
         ELSE json_patch(t.input_json,json_object('ChannelContext',json(i.route))) END,
    t.received_at, t.batch_source, t.state
FROM old_telegram_album_members t LEFT JOIN channel_import i ON i.bot_id=t.bot_id AND i.platform='telegram';

INSERT INTO telegram_effects(
    rowid, operation_key, channel_id, account_id, sender_id, peer, source_key, kind, input_json,
    state, text, body, name, result_json, error, created_at)
SELECT t.rowid, t.operation_key, i.channel_id, t.account_id, t.sender_id, t.peer, t.source_key, t.kind,
    CASE WHEN t.input_json='{}' THEN '{}'
         ELSE json_patch(t.input_json,json_object('ChannelContext',json(i.route))) END, t.state,
    t.text, t.body, t.name, t.result_json, t.error, t.created_at
FROM old_telegram_effects t LEFT JOIN channel_import i ON i.bot_id=t.bot_id AND i.platform='telegram';

INSERT INTO telegram_managed_setups(
    rowid, id, channel_id, manager_id, username, expires_at, owner_id, telegram_bot_id, state)
SELECT t.rowid, t.id, i.channel_id, t.manager_id, t.username, t.expires_at, t.owner_id,
    t.telegram_bot_id, t.state
FROM old_telegram_managed_setups t LEFT JOIN channel_import i ON i.bot_id=t.bot_id AND i.platform='telegram';

INSERT INTO channel_webhook_queue(
    id, platform, account, event_id, channel_id, received_at, payload)
SELECT t.id, t.platform, t.account, t.event_id, i.channel_id, t.received_at, t.payload
FROM old_channel_webhook_queue t LEFT JOIN channel_import i ON i.bot_id=t.bot_id AND i.platform=t.platform;

INSERT INTO telegram_callbacks(
    rowid, id, channel_id, source_id, ordinal, peer, channel_context, session_id, execution_id,
    context_revision, label, object_id, action, message_id, expires_at, consumed_at)
SELECT t.rowid, t.id, i.channel_id, t.source_id, t.ordinal, t.peer,
    json_patch(t.channel_context,i.route), t.session_id, t.execution_id, t.context_revision,
    t.label, t.object_id, t.action, t.message_id, t.expires_at, t.consumed_at
FROM old_telegram_callbacks t LEFT JOIN channel_import i ON i.bot_id=t.bot_id AND i.platform='telegram';

INSERT INTO outbox_messages(
    rowid, id, event_id, bot_id, channel_id, session_id, source_submission_id, kind, peer,
    channel_context, topic_key, body, reason, rendered_message, remote_ids, status, retry_at,
    attempts, error, created_at, delivered_at, deliver_after)
SELECT t.rowid, t.id, t.event_id, (SELECT bot_id FROM sessions WHERE id=t.session_id),
    coalesce(i.channel_id,''), t.session_id, t.source_submission_id, t.kind, t.peer,
    CASE WHEN i.route IS NULL THEN t.channel_context ELSE json_patch(t.channel_context,i.route) END,
    t.topic_key, t.body, t.reason, t.rendered_message, t.remote_ids, t.status, t.retry_at,
    t.attempts, t.error, t.created_at, t.delivered_at, t.deliver_after
FROM old_outbox_messages t LEFT JOIN channel_import i ON i.bot_id=t.bot_id AND i.platform=t.channel;

INSERT INTO outbox_files SELECT * FROM old_outbox_files;

-- WeChat keyed cursors by provider account and owner. An unpaired owner's
-- old token stays in the protected backup and cannot authorize a new owner.
INSERT INTO wechat_runtime
SELECT s.channel_id,r.owner,r.cursor,r.context_token,r.context_message_id,r.pause_until
FROM old_wechat_runtime r JOIN wechat_settings s ON s.wechat_bot_id=r.bot_id AND s.owner=r.owner;

CREATE VIEW configured_channel_addresses AS
SELECT s.channel_id, 'telegram' AS platform, substr(s.token, 1, instr(s.token, ':') - 1) AS account_id,
       'telegram:' || CAST(u.value AS INTEGER) AS peer,
       substr(s.token, 1, instr(s.token, ':') - 1) || '/telegram:' || CAST(u.value AS INTEGER) AS id
FROM telegram_settings s, json_each('[' || replace(json_quote(replace(s.allowed_users, ' ', '')), ',', '","') || ']') u
WHERE CAST(u.value AS INTEGER) > 0 AND CAST(CAST(u.value AS INTEGER) AS TEXT) = u.value
UNION ALL
SELECT channel_id, 'feishu', app_id, 'feishu:' || owner_id, app_id || '/feishu:' || owner_id
FROM feishu_settings WHERE owner_id <> ''
UNION ALL
SELECT channel_id, 'wechat', wechat_bot_id, 'wechat:' || owner, wechat_bot_id || '/wechat:' || owner
FROM wechat_settings WHERE owner <> '';

-- A missing cursor could replay an entire WeChat batch. Abort before
-- replacing the database if an active account cannot resume safely.
CREATE TABLE channel_import_check (
    missing_wechat_runtime INTEGER CHECK (missing_wechat_runtime=0),
    unroutable_pending_delivery INTEGER CHECK (unroutable_pending_delivery=0)
) STRICT;
INSERT INTO channel_import_check
SELECT EXISTS (SELECT 1 FROM wechat_settings s LEFT JOIN wechat_runtime r USING(channel_id,owner)
               WHERE r.channel_id IS NULL),
       EXISTS (SELECT 1 FROM outbox_messages o WHERE o.status='pending' AND o.channel<>'web'
               AND NOT EXISTS (SELECT 1 FROM configured_channel_addresses a
                   WHERE a.channel_id=o.channel_id AND a.account_id=o.channel_context->>'accountId'
                   AND a.peer=CASE WHEN o.channel='telegram'
                       THEN coalesce('telegram:'||nullif(o.channel_context->>'senderId',''),o.peer)
                       ELSE o.peer END));
DROP TABLE channel_import_check;

-- An answer can belong to a delegated child. Its sender used the root account.
WITH RECURSIVE tree(id,bot_id) AS (
    SELECT id,bot_id FROM main_sessions WHERE project_id IS NULL
    UNION ALL SELECT s.id,t.bot_id FROM sessions s JOIN tree t ON t.id=s.parent_id
)
UPDATE submissions AS s SET channel_context=json_patch(s.channel_context,i.route),
    channel_revoked=s.channel_revoked OR NOT EXISTS (
        SELECT 1 FROM configured_channel_addresses a
        WHERE a.channel_id=i.channel_id AND a.account_id=s.channel_context->>'accountId'
          AND a.peer=CASE WHEN i.platform='telegram'
              THEN coalesce('telegram:'||nullif(s.channel_context->>'senderId',''),s.origin)
              ELSE s.origin END
    )
FROM tree t JOIN channel_import i ON i.bot_id=t.bot_id
WHERE s.session_id=t.id AND s.source IN ('user','wake') AND substr(s.origin,1,instr(s.origin,':')-1)=i.platform;

-- A deleted account leaves a tombstone. Never assign its input to a different owner.
WITH receipts(source_key,channel_id) AS (
    SELECT source_key, channel_context->>'channelId' FROM submissions
    WHERE source='user' AND source_key IS NOT NULL
    UNION ALL SELECT source_key,channel_id FROM channel_commands
    UNION ALL SELECT source_key,channel_id FROM telegram_album_members
    UNION ALL SELECT source_key,channel_id FROM telegram_effects WHERE kind='stt'
)
INSERT INTO channel_receipts(source_hash,channel_id,platform,version)
SELECT dex_channel_source_hash(source_key),
       CASE WHEN min(channel_id)=max(channel_id) THEN min(channel_id) END,
       substr(source_key,1,instr(source_key,':')-1),1
FROM receipts
WHERE source_key GLOB 'telegram:?*:?*' OR source_key GLOB 'feishu:?*:?*' OR source_key GLOB 'wechat:?*:?*'
GROUP BY source_key;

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
DROP TABLE old_wechat_runtime;
DROP TABLE channel_import;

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
CREATE INDEX channel_command_delivery ON channel_commands (channel_id, completed, delivered_at);
CREATE INDEX telegram_album_collect ON telegram_album_members(channel_id, state, group_key, batch_source);
CREATE INDEX telegram_effects_source ON telegram_effects(channel_id, source_key);
CREATE INDEX telegram_managed_setups_channel ON telegram_managed_setups(channel_id, expires_at);
CREATE INDEX channel_webhook_pending ON "channel_webhook_queue"(channel_id, platform, account, id) WHERE payload IS NOT NULL;
CREATE INDEX outbox_messages_pending ON outbox_messages (channel_id, channel, peer) WHERE status = 'pending';
-- +goose StatementBegin
CREATE TRIGGER revoke_deleted_telegram_albums BEFORE DELETE ON telegram_settings
BEGIN
    UPDATE telegram_album_members SET state = 'discarded'
    WHERE channel_id = OLD.channel_id AND state IN ('collecting', 'sealed');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER revoke_changed_telegram_albums AFTER UPDATE OF token, allowed_users ON telegram_settings
BEGIN
    UPDATE telegram_album_members SET state = 'discarded'
    WHERE channel_id = NEW.channel_id AND state IN ('collecting', 'sealed')
      AND (account_id <> substr(NEW.token, 1, instr(NEW.token, ':') - 1)
        OR instr(',' || replace(NEW.allowed_users, ' ', '') || ',', ',' || sender_id || ',') = 0);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER discard_deleted_telegram_effects BEFORE DELETE ON telegram_settings
BEGIN
    UPDATE telegram_effects SET state='discarded', body=NULL
    WHERE channel_id=OLD.channel_id AND (state IN ('ready','processing','unknown') OR input_json<>'{}' OR body IS NOT NULL);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER discard_revoked_telegram_effects AFTER UPDATE OF token, allowed_users ON telegram_settings
BEGIN
    UPDATE telegram_effects SET state='discarded', body=NULL
    WHERE channel_id=NEW.channel_id AND (state IN ('ready','processing','unknown') OR input_json<>'{}' OR body IS NOT NULL)
      AND (account_id<>substr(NEW.token,1,instr(NEW.token,':')-1)
        OR instr(','||replace(NEW.allowed_users,' ','')||',',','||sender_id||',')=0);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER telegram_managed_settings_insert AFTER INSERT ON telegram_settings BEGIN
    UPDATE telegram_managed_setups SET state = 'canceled' WHERE channel_id = NEW.channel_id AND state = 'pending';
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER telegram_managed_settings_update AFTER UPDATE OF token, allowed_users, options ON telegram_settings BEGIN
    UPDATE telegram_managed_setups SET state = 'canceled' WHERE channel_id = NEW.channel_id AND state = 'pending';
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER telegram_managed_settings_delete AFTER DELETE ON telegram_settings BEGIN
    UPDATE telegram_managed_setups SET state = 'canceled' WHERE channel_id = OLD.channel_id AND state = 'pending';
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER cancel_telegram_outbox_on_update AFTER UPDATE OF token, allowed_users ON telegram_settings
BEGIN INSERT INTO cancel_unpaired_channel_work VALUES (NEW.channel_id, 'telegram'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER cancel_telegram_outbox_on_delete AFTER DELETE ON telegram_settings
BEGIN INSERT INTO cancel_unpaired_channel_work VALUES (OLD.channel_id, 'telegram'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER cancel_feishu_outbox_on_update AFTER UPDATE OF app_id, owner_id ON feishu_settings
BEGIN INSERT INTO cancel_unpaired_channel_work VALUES (NEW.channel_id, 'feishu'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER cancel_feishu_outbox_on_delete AFTER DELETE ON feishu_settings
BEGIN INSERT INTO cancel_unpaired_channel_work VALUES (OLD.channel_id, 'feishu'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER cancel_wechat_outbox_on_update AFTER UPDATE OF wechat_bot_id, owner ON wechat_settings
WHEN NEW.wechat_bot_id <> OLD.wechat_bot_id OR NEW.owner <> OLD.owner
BEGIN
    DELETE FROM wechat_runtime WHERE channel_id=OLD.channel_id;
    INSERT INTO cancel_unpaired_channel_work VALUES (NEW.channel_id, 'wechat');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER cancel_wechat_outbox_on_delete AFTER DELETE ON wechat_settings
BEGIN
    DELETE FROM wechat_runtime WHERE channel_id=OLD.channel_id;
    INSERT INTO cancel_unpaired_channel_work VALUES (OLD.channel_id, 'wechat');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER fail_unpaired_outbox AFTER INSERT ON outbox_messages
WHEN NEW.status = 'pending' AND NEW.peer <> '' AND NOT EXISTS (
    SELECT 1 FROM configured_channel_addresses a
    WHERE a.channel_id = NEW.channel_id AND a.platform = NEW.channel
      AND a.account_id = NEW.channel_context ->> 'accountId'
      AND a.peer = CASE WHEN NEW.channel = 'telegram'
          THEN coalesce('telegram:' || nullif(NEW.channel_context ->> 'senderId', ''), NEW.peer)
          ELSE NEW.peer END
)
BEGIN
    UPDATE outbox_messages SET status = 'failed', error = 'channel is not paired' WHERE id = NEW.id;
END;
-- +goose StatementEnd
CREATE INDEX channel_commands_ingress ON channel_commands (json_extract(channel_context, '$.targetId'), received_at) WHERE completed = 1 AND received_at > 0;
CREATE INDEX task_notice_progress ON outbox_messages(topic_key) WHERE status = 'pending' AND rendered_message = '';
CREATE INDEX outbox_messages_web_session ON outbox_messages (session_id) WHERE channel = 'web';
CREATE VIEW bot_channel_addresses AS
SELECT a.id, c.bot_id, a.platform, a.account_id, a.peer, c.id AS channel_id, c.version, c.target_session_id
FROM configured_channel_addresses a JOIN channel_destinations c
ON c.id=a.channel_id AND c.platform=a.platform WHERE c.project_id IS NULL;
CREATE VIEW cancel_unpaired_channel_work AS SELECT channel_id, platform FROM configured_channel_addresses WHERE 0;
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
    WHERE channel_id = NEW.channel_id AND channel = NEW.platform AND status = 'pending' AND NOT EXISTS (
        SELECT 1 FROM configured_channel_addresses a
        WHERE a.channel_id = NEW.channel_id AND a.platform = NEW.platform
          AND a.account_id = outbox_messages.channel_context ->> 'accountId'
          AND a.peer = CASE WHEN NEW.platform = 'telegram'
              THEN coalesce('telegram:' || nullif(outbox_messages.channel_context ->> 'senderId', ''), outbox_messages.peer)
              ELSE outbox_messages.peer END
    );
    UPDATE channel_commands SET delivered_at = unixepoch() * 1000, answer = ''
    WHERE channel_id = NEW.channel_id AND peer LIKE NEW.platform || ':%' AND delivered_at IS NULL AND NOT EXISTS (
        SELECT 1 FROM configured_channel_addresses a
        WHERE a.channel_id = NEW.channel_id AND a.platform = NEW.platform
          AND a.account_id = channel_commands.channel_context ->> 'accountId'
          AND a.peer = CASE WHEN NEW.platform = 'telegram'
              THEN coalesce('telegram:' || nullif(channel_commands.channel_context ->> 'senderId', ''), channel_commands.peer)
              ELSE channel_commands.peer END
    );
    DELETE FROM telegram_callbacks
    WHERE NEW.platform = 'telegram' AND channel_id = NEW.channel_id AND consumed_at IS NULL AND NOT EXISTS (
        SELECT 1 FROM configured_channel_addresses a
        WHERE a.channel_id = NEW.channel_id AND a.platform = 'telegram'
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
        AND primary_notification_target IN (SELECT id FROM configured_channel_addresses WHERE channel_id=NEW.id AND platform=NEW.platform);
    UPDATE automations SET notification_route='none', notification_target=NULL
        WHERE bot_id=(SELECT bot_id FROM main_sessions WHERE id=OLD.target_session_id AND project_id IS NULL)
        AND notification_target IN (SELECT id FROM configured_channel_addresses WHERE channel_id=NEW.id AND platform=NEW.platform);
    UPDATE telegram_settings SET pairing_code = '', pairing_expires = 0
    WHERE NEW.platform = 'telegram' AND channel_id=NEW.id;
    UPDATE feishu_settings SET pairing_code = '', pairing_expires_at = 0
    WHERE NEW.platform = 'feishu' AND channel_id=NEW.id;
    UPDATE submissions SET channel_revoked = 1
    WHERE origin LIKE NEW.platform || ':%' AND source = 'user' AND channel_revoked = 0
      AND json_extract(channel_context, '$.channelId') = NEW.id;
    UPDATE questions SET status = 'dismissed', settled_at = NEW.changed_at
    WHERE status = 'open' AND source_submission_id IN (SELECT id FROM submissions WHERE channel_revoked = 1 AND origin LIKE NEW.platform || ':%' AND json_extract(channel_context, '$.channelId') = NEW.id);
    UPDATE telegram_album_members SET state = 'discarded'
    WHERE NEW.platform = 'telegram' AND channel_id=NEW.id AND state IN ('collecting', 'sealed');
    UPDATE telegram_effects SET state = 'discarded', body = NULL
    WHERE NEW.platform = 'telegram' AND channel_id=NEW.id AND (input_json <> '{}' OR body IS NOT NULL OR state IN ('ready', 'processing'));
    UPDATE telegram_managed_setups SET state = 'canceled' WHERE NEW.platform = 'telegram' AND channel_id=NEW.id AND state = 'pending';
    UPDATE outbox_messages SET status = 'superseded'
    WHERE channel_id=NEW.id AND channel = NEW.platform AND status = 'pending';
    UPDATE channel_commands SET completed = 1, delivered_at = NEW.changed_at, received_at = 0
    WHERE channel_id=NEW.id AND peer LIKE NEW.platform || ':%';
    UPDATE channel_webhook_queue SET payload = NULL
    WHERE channel_id=NEW.id AND platform = NEW.platform AND payload IS NOT NULL;
END;
-- +goose StatementEnd

-- A command can finish intake after a switch revoked earlier receipts.
-- +goose StatementBegin
CREATE TRIGGER reject_late_command AFTER INSERT ON channel_commands
WHEN NOT EXISTS (
    SELECT 1 FROM channel_destinations c WHERE c.id=NEW.channel_id
      AND c.id=NEW.channel_context ->> 'channelId' AND c.platform=substr(NEW.peer,1,instr(NEW.peer,':')-1)
      AND c.version=NEW.channel_context ->> 'bindingVersion'
      AND c.target_session_id=NEW.channel_context ->> 'targetId'
)
BEGIN
    UPDATE channel_commands SET completed=1, delivered_at=unixepoch()*1000, received_at=0, answer=''
    WHERE source_key=NEW.source_key;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER delete_channel BEFORE DELETE ON channels
BEGIN
    DELETE FROM outbox_messages WHERE channel_id=OLD.id;
END;
-- +goose StatementEnd

-- +goose Down
-- A rollback would drop the revocation and replay history.
CREATE TABLE channel_downgrade_blocked (blocked INTEGER CHECK (blocked=0)) STRICT;
INSERT INTO channel_downgrade_blocked VALUES (1);

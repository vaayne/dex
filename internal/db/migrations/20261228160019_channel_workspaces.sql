-- +goose Up
-- Existing Bot owners already use their Bot ID as the workspace runtime ID.
-- Keep the existing key values and allow one platform configuration per workspace.
-- The settings and callback columns retain their existing names for the adapters.
-- Recreate the settings triggers after the tables are back under their original names.
PRAGMA legacy_alter_table = ON;

CREATE TABLE telegram_settings_rekey (
    bot_id TEXT PRIMARY KEY REFERENCES bot_workspaces(runtime_id) ON DELETE CASCADE,
    token TEXT NOT NULL UNIQUE,
    allowed_users TEXT NOT NULL,
    pairing_code TEXT NOT NULL DEFAULT '',
    pairing_expires INTEGER NOT NULL DEFAULT 0,
    retry_at INTEGER NOT NULL DEFAULT 0,
    options TEXT NOT NULL DEFAULT '{}',
    webhook_url TEXT NOT NULL DEFAULT '',
    webhook_secret TEXT NOT NULL DEFAULT ''
) STRICT;
INSERT INTO telegram_settings_rekey (bot_id, token, allowed_users, pairing_code, pairing_expires, retry_at, options, webhook_url, webhook_secret)
SELECT bot_id, token, allowed_users, pairing_code, pairing_expires, retry_at, options, webhook_url, webhook_secret FROM telegram_settings;
DROP TABLE telegram_settings;
ALTER TABLE telegram_settings_rekey RENAME TO telegram_settings;

CREATE TABLE wechat_settings_rekey (
    bot_id TEXT PRIMARY KEY REFERENCES bot_workspaces(runtime_id) ON DELETE CASCADE,
    token TEXT NOT NULL,
    base_url TEXT NOT NULL,
    wechat_bot_id TEXT NOT NULL UNIQUE,
    owner TEXT NOT NULL
) STRICT;
INSERT INTO wechat_settings_rekey (bot_id, token, base_url, wechat_bot_id, owner)
SELECT bot_id, token, base_url, wechat_bot_id, owner FROM wechat_settings;
DROP TABLE wechat_settings;
ALTER TABLE wechat_settings_rekey RENAME TO wechat_settings;

CREATE TABLE feishu_settings_rekey (
    bot_id TEXT PRIMARY KEY REFERENCES bot_workspaces(runtime_id) ON DELETE CASCADE,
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
INSERT INTO feishu_settings_rekey (bot_id, app_id, app_secret, brand, owner_id, pairing_code, pairing_expires_at, reactions, verification_token, encrypt_key)
SELECT bot_id, app_id, app_secret, brand, owner_id, pairing_code, pairing_expires_at, reactions, verification_token, encrypt_key FROM feishu_settings;
DROP TABLE feishu_settings;
ALTER TABLE feishu_settings_rekey RENAME TO feishu_settings;

CREATE TABLE channel_webhook_queue_rekey (
    id INTEGER PRIMARY KEY,
    platform TEXT NOT NULL,
    account TEXT NOT NULL,
    event_id TEXT NOT NULL,
    bot_id TEXT NOT NULL REFERENCES bot_workspaces(runtime_id) ON DELETE CASCADE,
    received_at INTEGER NOT NULL,
    payload BLOB,
    account_grant TEXT NOT NULL DEFAULT '',
    UNIQUE (platform, account, event_id)
) STRICT;
INSERT INTO channel_webhook_queue_rekey (id, platform, account, event_id, bot_id, received_at, payload)
SELECT id, platform, account, event_id, bot_id, received_at, payload FROM channel_webhook_queue;
DROP TABLE channel_webhook_queue;
ALTER TABLE channel_webhook_queue_rekey RENAME TO channel_webhook_queue;

PRAGMA legacy_alter_table = OFF;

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
CREATE TRIGGER cancel_wechat_outbox_on_update AFTER UPDATE OF wechat_bot_id, owner ON wechat_settings
BEGIN INSERT INTO cancel_unpaired_channel_work VALUES (NEW.bot_id, 'wechat'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER cancel_wechat_outbox_on_delete AFTER DELETE ON wechat_settings
BEGIN INSERT INTO cancel_unpaired_channel_work VALUES (OLD.bot_id, 'wechat'); END;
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
CREATE TRIGGER clear_account_wechat_state_on_delete AFTER DELETE ON wechat_settings
WHEN EXISTS (SELECT 1 FROM account_enrollment)
BEGIN
    DELETE FROM wechat_runtime WHERE bot_id = OLD.wechat_bot_id AND owner = OLD.owner;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER clear_account_wechat_state_on_replace AFTER UPDATE OF wechat_bot_id, owner ON wechat_settings
WHEN EXISTS (SELECT 1 FROM account_enrollment)
    AND (OLD.wechat_bot_id <> NEW.wechat_bot_id OR OLD.owner <> NEW.owner)
BEGIN
    DELETE FROM wechat_runtime WHERE bot_id = OLD.wechat_bot_id AND owner = OLD.owner;
END;
-- +goose StatementEnd

CREATE INDEX channel_webhook_handled_received_at ON "channel_webhook_queue"(received_at) WHERE payload IS NULL;

CREATE INDEX channel_webhook_pending ON "channel_webhook_queue"(bot_id, platform, account, id) WHERE payload IS NOT NULL;

ALTER TABLE bot_workspaces ADD COLUMN primary_notification_target TEXT;

CREATE TABLE account_channel_bindings (
    runtime_id TEXT NOT NULL REFERENCES bot_workspaces(runtime_id) ON DELETE CASCADE,
    platform TEXT NOT NULL CHECK (platform IN ('telegram', 'feishu', 'wechat')),
    generation TEXT NOT NULL UNIQUE,
    bot_grant TEXT NOT NULL,
    PRIMARY KEY (runtime_id, platform)
) STRICT;

CREATE TABLE account_channel_inputs (
    submission_id TEXT PRIMARY KEY REFERENCES submissions(id) ON DELETE CASCADE,
    runtime_id TEXT NOT NULL REFERENCES bot_workspaces(runtime_id) ON DELETE CASCADE,
    account_grant TEXT NOT NULL
) STRICT;

DROP TRIGGER fail_unpaired_outbox;
-- +goose StatementBegin
CREATE TRIGGER fail_unpaired_outbox AFTER INSERT ON outbox_messages
WHEN NEW.status = 'pending' AND NEW.peer <> '' AND NOT EXISTS (
    SELECT 1 FROM configured_channel_addresses a
    WHERE a.bot_id = coalesce((SELECT i.runtime_id FROM account_channel_inputs i WHERE i.submission_id = NEW.source_submission_id), NEW.bot_id) AND a.platform = NEW.channel
      AND a.account_id = NEW.channel_context ->> 'accountId'
      AND a.peer = CASE WHEN NEW.channel = 'telegram'
          THEN coalesce('telegram:' || nullif(NEW.channel_context ->> 'senderId', ''), NEW.peer)
          ELSE NEW.peer END
)
BEGIN
    UPDATE outbox_messages SET status = 'failed', error = 'channel is not paired' WHERE id = NEW.id;
END;
-- +goose StatementEnd

-- +goose Down
CREATE TEMP TABLE reject_account_channel_downgrade (blocked INTEGER CHECK (blocked = 0)) STRICT;
-- Validate ownership before the first destructive change. Some rows keep
-- their user ID without a foreign key because the original table predates users.
INSERT INTO reject_account_channel_downgrade
SELECT 1 WHERE EXISTS (SELECT 1 FROM account_enrollment)
    OR EXISTS (SELECT 1 FROM users WHERE id <> 'owner')
    OR EXISTS (SELECT 1 FROM bots WHERE owner_id <> 'owner')
    OR EXISTS (SELECT 1 FROM providers WHERE owner_id <> 'owner')
    OR EXISTS (SELECT 1 FROM runners WHERE owner_id <> 'owner')
    OR EXISTS (SELECT 1 FROM tasks WHERE user_id <> 'owner')
    OR EXISTS (SELECT 1 FROM automations WHERE user_id <> 'owner')
    OR EXISTS (SELECT 1 FROM dreams WHERE user_id <> 'owner')
    OR EXISTS (SELECT 1 FROM event_subscriptions WHERE user_id <> 'owner')
    OR EXISTS (SELECT 1 FROM events WHERE user_id <> 'owner')
    OR EXISTS (SELECT 1 FROM task_delivery_grants WHERE user_id <> 'owner');
DROP TABLE reject_account_channel_downgrade;

DROP TRIGGER fail_unpaired_outbox;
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
DROP TABLE account_channel_inputs;
DROP TABLE account_channel_bindings;
ALTER TABLE bot_workspaces DROP COLUMN primary_notification_target;

PRAGMA legacy_alter_table = ON;

CREATE TABLE telegram_settings_rekey (
    bot_id TEXT PRIMARY KEY REFERENCES "bots"(id),
    token TEXT NOT NULL UNIQUE,
    allowed_users TEXT NOT NULL,
    pairing_code TEXT NOT NULL DEFAULT '',
    pairing_expires INTEGER NOT NULL DEFAULT 0,
    retry_at INTEGER NOT NULL DEFAULT 0,
    options TEXT NOT NULL DEFAULT '{}',
    webhook_url TEXT NOT NULL DEFAULT '',
    webhook_secret TEXT NOT NULL DEFAULT ''
) STRICT;
INSERT INTO telegram_settings_rekey (bot_id, token, allowed_users, pairing_code, pairing_expires, retry_at, options, webhook_url, webhook_secret)
SELECT bot_id, token, allowed_users, pairing_code, pairing_expires, retry_at, options, webhook_url, webhook_secret FROM telegram_settings;
DROP TABLE telegram_settings;
ALTER TABLE telegram_settings_rekey RENAME TO telegram_settings;

CREATE TABLE wechat_settings_rekey (
    bot_id TEXT PRIMARY KEY REFERENCES "bots"(id),
    token TEXT NOT NULL,
    base_url TEXT NOT NULL,
    wechat_bot_id TEXT NOT NULL UNIQUE,
    owner TEXT NOT NULL
) STRICT;
INSERT INTO wechat_settings_rekey (bot_id, token, base_url, wechat_bot_id, owner)
SELECT bot_id, token, base_url, wechat_bot_id, owner FROM wechat_settings;
DROP TABLE wechat_settings;
ALTER TABLE wechat_settings_rekey RENAME TO wechat_settings;

CREATE TABLE feishu_settings_rekey (
    bot_id TEXT PRIMARY KEY REFERENCES "bots"(id),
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
INSERT INTO feishu_settings_rekey (bot_id, app_id, app_secret, brand, owner_id, pairing_code, pairing_expires_at, reactions, verification_token, encrypt_key)
SELECT bot_id, app_id, app_secret, brand, owner_id, pairing_code, pairing_expires_at, reactions, verification_token, encrypt_key FROM feishu_settings;
DROP TABLE feishu_settings;
ALTER TABLE feishu_settings_rekey RENAME TO feishu_settings;

CREATE TABLE channel_webhook_queue_rekey (
    id INTEGER PRIMARY KEY,
    platform TEXT NOT NULL,
    account TEXT NOT NULL,
    event_id TEXT NOT NULL,
    bot_id TEXT NOT NULL REFERENCES "bots"(id) ON DELETE CASCADE,
    received_at INTEGER NOT NULL,
    payload BLOB,
    UNIQUE (platform, account, event_id)
) STRICT;
INSERT INTO channel_webhook_queue_rekey (id, platform, account, event_id, bot_id, received_at, payload)
SELECT id, platform, account, event_id, bot_id, received_at, payload FROM channel_webhook_queue;
DROP TABLE channel_webhook_queue;
ALTER TABLE channel_webhook_queue_rekey RENAME TO channel_webhook_queue;

PRAGMA legacy_alter_table = OFF;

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
CREATE TRIGGER cancel_wechat_outbox_on_update AFTER UPDATE OF wechat_bot_id, owner ON wechat_settings
BEGIN INSERT INTO cancel_unpaired_channel_work VALUES (NEW.bot_id, 'wechat'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER cancel_wechat_outbox_on_delete AFTER DELETE ON wechat_settings
BEGIN INSERT INTO cancel_unpaired_channel_work VALUES (OLD.bot_id, 'wechat'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER cancel_feishu_outbox_on_update AFTER UPDATE OF app_id, owner_id ON feishu_settings
BEGIN INSERT INTO cancel_unpaired_channel_work VALUES (NEW.bot_id, 'feishu'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER cancel_feishu_outbox_on_delete AFTER DELETE ON feishu_settings
BEGIN INSERT INTO cancel_unpaired_channel_work VALUES (OLD.bot_id, 'feishu'); END;
-- +goose StatementEnd

CREATE INDEX channel_webhook_handled_received_at ON "channel_webhook_queue"(received_at) WHERE payload IS NULL;

CREATE INDEX channel_webhook_pending ON "channel_webhook_queue"(bot_id, platform, account, id) WHERE payload IS NOT NULL;

-- +goose Up
-- Older Draft builds stored a routing switch and retired dex token when the
-- first user credential appeared. Existing user credentials stay in place.
DROP TRIGGER retire_token;
DROP TRIGGER retire_token_for_member;
DROP TRIGGER reject_legacy_token;
DROP TRIGGER reject_legacy_start;
DROP TRIGGER clear_account_wechat_state_on_delete;
DROP TRIGGER clear_account_wechat_state_on_replace;
DROP TABLE account_enrollment;

CREATE TABLE account_web_inputs (
    submission_id TEXT PRIMARY KEY REFERENCES submissions(id) ON DELETE CASCADE,
    request_id TEXT NOT NULL,
    grant TEXT NOT NULL
) STRICT;

ALTER TABLE telegram_managed_setups ADD COLUMN app_user_id TEXT NOT NULL DEFAULT 'owner';
ALTER TABLE telegram_managed_setups ADD COLUMN app_auth_epoch INTEGER NOT NULL DEFAULT 0;

INSERT INTO account_preferences(user_id, provider_groups, context_window,
    quiet_hours_start, quiet_hours_end, quiet_hours_timezone)
SELECT 'owner', s.provider_groups, s.context_window, n.quiet_hours_start,
    n.quiet_hours_end, n.quiet_hours_timezone
FROM system_settings s CROSS JOIN notification_settings n
WHERE s.id=1 AND n.id=1
ON CONFLICT(user_id) DO NOTHING;

ALTER TABLE access_token ADD COLUMN credential_digest BLOB REFERENCES user_tokens(digest) ON DELETE CASCADE;
ALTER TABLE user_tokens ADD COLUMN configured INTEGER NOT NULL DEFAULT 0 CHECK(configured IN (0,1));

CREATE VIEW active_account_credentials AS
SELECT t.* FROM user_tokens t JOIN users u ON u.id=t.user_id
WHERE t.revoked_at IS NULL AND u.disabled_at IS NULL AND t.auth_epoch=u.auth_epoch
    AND (t.expires_at IS NULL OR t.expires_at>unixepoch('subsec')*1000)
    AND (t.digest IS NOT (SELECT credential_digest FROM access_token)
        OR NOT EXISTS (
            SELECT 1 FROM user_tokens override
            WHERE override.configured=1 AND override.user_id=t.user_id
                AND override.revoked_at IS NULL AND override.auth_epoch=u.auth_epoch
                AND (override.expires_at IS NULL OR override.expires_at>unixepoch('subsec')*1000)
        ));

-- +goose StatementBegin
CREATE TRIGGER forget_revoked_installation_token AFTER UPDATE OF revoked_at ON user_tokens
WHEN NEW.revoked_at IS NOT NULL AND OLD.revoked_at IS NULL
BEGIN
    DELETE FROM access_token WHERE credential_digest=NEW.digest;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER forget_installation_token_on_epoch_change AFTER UPDATE OF auth_epoch ON users
WHEN NEW.auth_epoch<>OLD.auth_epoch
BEGIN
    DELETE FROM access_token
    WHERE credential_digest IN (SELECT digest FROM user_tokens WHERE user_id=NEW.id);
END;
-- +goose StatementEnd

-- Released pre-account builds always attempt to insert the default Bot on
-- startup, including when it exists. An explicit rollback removes this guard.
-- +goose StatementBegin
CREATE TRIGGER require_account_server BEFORE INSERT ON bots
WHEN NEW.id='default' AND (EXISTS (SELECT 1 FROM user_tokens) OR EXISTS (SELECT 1 FROM users WHERE id<>'owner'))
BEGIN
    SELECT RAISE(ABORT,'account database requires an account-aware server');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER clear_account_wechat_state_on_delete AFTER DELETE ON wechat_settings
BEGIN
    DELETE FROM wechat_runtime WHERE bot_id=OLD.wechat_bot_id AND owner=OLD.owner;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER clear_account_wechat_state_on_replace AFTER UPDATE OF wechat_bot_id, owner ON wechat_settings
WHEN OLD.wechat_bot_id<>NEW.wechat_bot_id OR OLD.owner<>NEW.owner
BEGIN
    DELETE FROM wechat_runtime WHERE bot_id=OLD.wechat_bot_id AND owner=OLD.owner;
END;
-- +goose StatementEnd

-- Resolve control acknowledgements and private feedback through the receiving account workspace.
DROP TRIGGER fail_unpaired_outbox;
-- +goose StatementBegin
CREATE TRIGGER fail_unpaired_outbox AFTER INSERT ON outbox_messages
WHEN NEW.status = 'pending' AND NEW.peer <> '' AND NOT EXISTS (
    SELECT 1 FROM configured_channel_addresses a
    WHERE a.bot_id = coalesce(
        (SELECT i.runtime_id FROM account_channel_inputs i WHERE i.submission_id = NEW.source_submission_id),
        CASE WHEN NEW.kind IN ('control', 'feedback') AND NEW.id GLOB 'account-notice:*' THEN (
            SELECT w.runtime_id
            FROM sessions s JOIN bot_workspaces w ON w.user_id = s.user_id AND w.bot_id = s.bot_id
            JOIN account_channel_bindings b ON b.runtime_id = w.runtime_id
            WHERE s.id = NEW.session_id AND s.bot_id = NEW.bot_id
              AND b.generation = NEW.topic_key AND b.platform = NEW.channel
        ) ELSE NEW.bot_id END
    ) AND a.platform = NEW.channel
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
CREATE TEMP TABLE reject_account_installation_downgrade (blocked INTEGER CHECK (blocked = 0)) STRICT;
-- Validate ownership before the first destructive change. Some rows keep
-- their user ID without a foreign key because the original table predates users.
INSERT INTO reject_account_installation_downgrade
SELECT 1 WHERE EXISTS (SELECT 1 FROM users WHERE id <> 'owner')
    OR EXISTS (SELECT 1 FROM bots WHERE deleted_at IS NOT NULL)
    OR EXISTS (SELECT 1 FROM bots WHERE owner_id <> 'owner')
    OR EXISTS (SELECT 1 FROM providers WHERE owner_id <> 'owner')
    OR EXISTS (SELECT 1 FROM runners WHERE owner_id <> 'owner')
    OR EXISTS (SELECT 1 FROM tasks WHERE user_id <> 'owner')
    OR EXISTS (SELECT 1 FROM automations WHERE user_id <> 'owner')
    OR EXISTS (SELECT 1 FROM dreams WHERE user_id <> 'owner')
    OR EXISTS (SELECT 1 FROM event_subscriptions WHERE user_id <> 'owner')
    OR EXISTS (SELECT 1 FROM events WHERE user_id <> 'owner')
    OR EXISTS (SELECT 1 FROM task_delivery_grants WHERE user_id <> 'owner');
DROP TABLE reject_account_installation_downgrade;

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

DROP TABLE account_web_inputs;
UPDATE telegram_managed_setups SET state='canceled' WHERE state='pending' AND NOT EXISTS (
    SELECT 1 FROM users u WHERE u.id=app_user_id AND u.role='admin'
        AND u.disabled_at IS NULL AND u.auth_epoch=app_auth_epoch
);
ALTER TABLE telegram_managed_setups DROP COLUMN app_auth_epoch;
ALTER TABLE telegram_managed_setups DROP COLUMN app_user_id;
DROP TRIGGER require_account_server;
DROP TRIGGER forget_revoked_installation_token;
DROP TRIGGER forget_installation_token_on_epoch_change;
DROP VIEW active_account_credentials;
ALTER TABLE access_token DROP COLUMN credential_digest;
ALTER TABLE user_tokens DROP COLUMN configured;
DROP TRIGGER clear_account_wechat_state_on_delete;
DROP TRIGGER clear_account_wechat_state_on_replace;

CREATE TABLE account_enrollment (
    id INTEGER PRIMARY KEY CHECK(id=1)
) STRICT;

-- The previous Draft must open this database in its account stack after an
-- explicit downgrade. The raw credential remains available after full rollback.
INSERT INTO account_enrollment(id) SELECT 1 WHERE EXISTS (SELECT 1 FROM user_tokens);

-- +goose StatementBegin
CREATE TRIGGER retire_token AFTER INSERT ON user_tokens
BEGIN
    INSERT OR IGNORE INTO account_enrollment(id) VALUES(1);
    DELETE FROM access_token;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retire_token_for_member AFTER INSERT ON users WHEN NEW.id<>'owner'
BEGIN
    INSERT OR IGNORE INTO account_enrollment(id) VALUES(1);
    DELETE FROM access_token;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER reject_legacy_token BEFORE INSERT ON access_token
WHEN EXISTS (SELECT 1 FROM account_enrollment)
BEGIN
    SELECT RAISE(ABORT,'account database requires an account-aware server');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER reject_legacy_start BEFORE INSERT ON bots
WHEN NEW.id='default' AND EXISTS (SELECT 1 FROM account_enrollment)
BEGIN
    SELECT RAISE(ABORT,'account database requires an account-aware server');
END;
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

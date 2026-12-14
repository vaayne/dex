-- +goose Up
-- Web notifications are Outbox messages on the web channel, already delivered
-- to the timeline. Channel notification targets come directly from
-- configured_channel_addresses instead of a shadow table.
INSERT INTO outbox_messages (
    id, event_id, bot_id, session_id, source_submission_id,
    kind, peer, body, status, created_at, delivered_at
)
SELECT
    CASE WHEN EXISTS (SELECT 1 FROM outbox_messages o WHERE o.id = n.id) THEN 'web:' || n.id ELSE n.id END,
    n.event_id, n.bot_id, n.session_id, n.source_submission_id,
    'proactive', 'web:timeline', n.body, 'sent', n.created_at, n.created_at
FROM web_notifications n
ORDER BY n.rowid;

DROP TABLE web_notifications;
CREATE INDEX outbox_messages_web_session ON outbox_messages (session_id) WHERE channel = 'web';

DROP TRIGGER cancel_unpaired_channel_work;
DROP TRIGGER clear_revoked_automation_target;
DROP TRIGGER automation_notification_target_update;
DROP TRIGGER automation_notification_target_insert;
DROP TRIGGER bot_notification_target_update;
DROP TRIGGER automation_notification_target_identity;
DROP VIEW cancel_unpaired_channel_work;
DROP VIEW configured_channel_addresses;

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

CREATE VIEW cancel_unpaired_channel_work AS SELECT bot_id, platform FROM configured_channel_addresses WHERE 0;

ALTER TABLE bots ADD COLUMN primary_notification_target TEXT;
UPDATE bots SET primary_notification_target = (
    SELECT a.id FROM automation_notification_targets t
    JOIN configured_channel_addresses a
      ON a.bot_id = t.bot_id AND a.platform = t.platform AND a.account_id = t.account_id AND a.peer = t.peer
    WHERE t.id = bots.primary_notification_target_id AND t.bot_id = bots.id
) WHERE primary_notification_target_id IS NOT NULL;
ALTER TABLE bots DROP COLUMN primary_notification_target_id;

ALTER TABLE automations ADD COLUMN notification_target TEXT;
UPDATE automations SET notification_target = (
    SELECT a.id FROM automation_notification_targets t
    JOIN configured_channel_addresses a
      ON a.bot_id = t.bot_id AND a.platform = t.platform AND a.account_id = t.account_id AND a.peer = t.peer
    WHERE t.id = automations.notification_target_id AND t.bot_id = automations.bot_id
) WHERE notification_target_id IS NOT NULL;
UPDATE automations SET notification_route = 'none'
WHERE notification_route = 'target' AND notification_target IS NULL;
ALTER TABLE automations DROP COLUMN notification_target_id;

DROP TABLE automation_notification_targets;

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

-- +goose Down
DROP TRIGGER cancel_unpaired_channel_work;
DROP TRIGGER automation_notification_target_update;
DROP TRIGGER automation_notification_target_insert;
DROP TRIGGER bot_notification_target_update;
DROP VIEW cancel_unpaired_channel_work;
DROP VIEW configured_channel_addresses;

CREATE TABLE automation_notification_targets (
    id TEXT PRIMARY KEY,
    bot_id TEXT NOT NULL REFERENCES bots(id),
    platform TEXT NOT NULL CHECK (platform IN ('telegram', 'feishu', 'wechat')),
    account_id TEXT NOT NULL,
    peer TEXT NOT NULL,
    UNIQUE (bot_id, platform, account_id, peer)
) STRICT;

CREATE VIEW configured_channel_addresses AS
SELECT s.bot_id, 'telegram' AS platform, substr(s.token, 1, instr(s.token, ':') - 1) AS account_id,
       'telegram:' || CAST(u.value AS INTEGER) AS peer
FROM telegram_settings s, json_each('[' || replace(json_quote(replace(s.allowed_users, ' ', '')), ',', '","') || ']') u
WHERE CAST(u.value AS INTEGER) > 0 AND CAST(CAST(u.value AS INTEGER) AS TEXT) = u.value
UNION ALL
SELECT bot_id, 'feishu', app_id, 'feishu:' || owner_id FROM feishu_settings WHERE owner_id <> ''
UNION ALL
SELECT bot_id, 'wechat', wechat_bot_id, 'wechat:' || owner FROM wechat_settings WHERE owner <> '';

CREATE VIEW cancel_unpaired_channel_work AS SELECT bot_id, platform FROM configured_channel_addresses WHERE 0;

INSERT INTO automation_notification_targets (id, bot_id, platform, account_id, peer)
SELECT bot_id || '/' || account_id || '/' || peer, bot_id, platform, account_id, peer
FROM configured_channel_addresses;

ALTER TABLE bots ADD COLUMN primary_notification_target_id TEXT REFERENCES automation_notification_targets(id) ON DELETE SET NULL;
UPDATE bots SET primary_notification_target_id = (
    SELECT t.id FROM automation_notification_targets t
    WHERE t.bot_id = bots.id AND (t.account_id || '/' || t.peer) = bots.primary_notification_target
) WHERE primary_notification_target IS NOT NULL;
ALTER TABLE bots DROP COLUMN primary_notification_target;

ALTER TABLE automations ADD COLUMN notification_target_id TEXT REFERENCES automation_notification_targets(id) ON DELETE SET NULL;
UPDATE automations SET notification_target_id = (
    SELECT t.id FROM automation_notification_targets t
    WHERE t.bot_id = automations.bot_id AND (t.account_id || '/' || t.peer) = automations.notification_target
) WHERE notification_target IS NOT NULL;
ALTER TABLE automations DROP COLUMN notification_target;

-- +goose StatementBegin
CREATE TRIGGER automation_notification_target_identity BEFORE UPDATE ON automation_notification_targets
BEGIN SELECT RAISE(ABORT, 'notification target identity is immutable'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER bot_notification_target_update BEFORE UPDATE OF primary_notification_target_id ON bots
WHEN NEW.primary_notification_target_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM automation_notification_targets t WHERE t.id = NEW.primary_notification_target_id AND t.bot_id = NEW.id)
BEGIN SELECT RAISE(ABORT, 'notification target belongs to another agent'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER automation_notification_target_insert BEFORE INSERT ON automations
WHEN NEW.notification_target_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM automation_notification_targets t WHERE t.id = NEW.notification_target_id AND t.bot_id = NEW.bot_id)
BEGIN SELECT RAISE(ABORT, 'notification target belongs to another agent'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER automation_notification_target_update BEFORE UPDATE OF notification_target_id, bot_id ON automations
WHEN NEW.notification_target_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM automation_notification_targets t WHERE t.id = NEW.notification_target_id AND t.bot_id = NEW.bot_id)
BEGIN SELECT RAISE(ABORT, 'notification target belongs to another agent'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER clear_revoked_automation_target BEFORE DELETE ON automation_notification_targets
BEGIN
    UPDATE automations SET notification_route = 'none', notification_target_id = NULL
    WHERE bot_id = OLD.bot_id AND notification_target_id = OLD.id;
END;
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
    DELETE FROM automation_notification_targets
    WHERE bot_id = NEW.bot_id AND platform = NEW.platform AND NOT EXISTS (
        SELECT 1 FROM configured_channel_addresses a
        WHERE a.bot_id = NEW.bot_id AND a.platform = NEW.platform
          AND a.account_id = automation_notification_targets.account_id AND a.peer = automation_notification_targets.peer
    );
END;
-- +goose StatementEnd

DROP INDEX outbox_messages_web_session;
CREATE TABLE web_notifications (
    id TEXT PRIMARY KEY,
    event_id TEXT NOT NULL UNIQUE,
    bot_id TEXT NOT NULL REFERENCES bots(id),
    session_id INTEGER NOT NULL REFERENCES sessions(id),
    source_submission_id TEXT NOT NULL REFERENCES submissions(id),
    body TEXT NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX web_notifications_session ON web_notifications (session_id);
INSERT INTO web_notifications (id, event_id, bot_id, session_id, source_submission_id, body, created_at)
SELECT CASE WHEN id LIKE 'web:%' THEN substr(id, 5) ELSE id END,
       event_id, bot_id, session_id, source_submission_id, body, created_at
FROM outbox_messages
WHERE channel = 'web' AND source_submission_id IS NOT NULL
ORDER BY rowid;
DELETE FROM outbox_messages WHERE channel = 'web';

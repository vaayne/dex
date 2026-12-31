-- +goose Up
CREATE TABLE channel_targets (
    bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    platform TEXT NOT NULL CHECK(platform IN ('telegram','feishu','wechat')),
    project_id TEXT REFERENCES projects(id),
    version INTEGER NOT NULL,
    changed_at INTEGER NOT NULL,
    PRIMARY KEY(bot_id, platform)
) STRICT;

-- +goose StatementBegin
CREATE TRIGGER switch_channel_target AFTER INSERT ON channel_targets
BEGIN
    UPDATE telegram_settings SET pairing_code = '', pairing_expires = 0
    WHERE NEW.platform = 'telegram' AND bot_id = NEW.bot_id;
    UPDATE feishu_settings SET pairing_code = '', pairing_expires_at = 0
    WHERE NEW.platform = 'feishu' AND bot_id = NEW.bot_id;
    UPDATE submissions SET channel_revoked = 1
    WHERE origin LIKE NEW.platform || ':%' AND source = 'user' AND channel_revoked = 0
      AND coalesce(json_extract(channel_context, '$.ownerId'),
          (SELECT bot_id FROM sessions WHERE id = session_id)) = NEW.bot_id;
    UPDATE questions SET status = 'dismissed', settled_at = NEW.changed_at
    WHERE status = 'open' AND source_submission_id IN (SELECT id FROM submissions WHERE channel_revoked = 1 AND origin LIKE NEW.platform || ':%' AND coalesce(json_extract(channel_context, '$.ownerId'), (SELECT bot_id FROM sessions WHERE id = session_id)) = NEW.bot_id);
    UPDATE telegram_album_members SET state = 'discarded'
    WHERE NEW.platform = 'telegram' AND bot_id = NEW.bot_id AND state IN ('collecting', 'sealed');
    UPDATE telegram_effects SET state = 'discarded', body = NULL
    WHERE NEW.platform = 'telegram' AND bot_id = NEW.bot_id AND (input_json <> '{}' OR body IS NOT NULL OR state IN ('ready', 'processing'));
    UPDATE telegram_managed_setups SET state = 'canceled' WHERE NEW.platform = 'telegram' AND bot_id = NEW.bot_id AND state = 'pending';
    UPDATE outbox_messages SET status = 'superseded'
    WHERE bot_id = NEW.bot_id AND channel = NEW.platform AND status = 'pending';
    UPDATE channel_commands SET completed = 1, delivered_at = NEW.changed_at, received_at = 0
    WHERE bot_id = NEW.bot_id AND peer LIKE NEW.platform || ':%';
    UPDATE channel_webhook_queue SET payload = NULL
    WHERE bot_id = NEW.bot_id AND platform = NEW.platform AND payload IS NOT NULL;
END;
-- +goose StatementEnd

-- Keep the digest after deletion so the same account cannot replay an input on another Bot.
CREATE TABLE channel_receipts (
    source_hash BLOB PRIMARY KEY,
    bot_id TEXT REFERENCES bots(id) ON DELETE SET NULL,
    platform TEXT NOT NULL,
    version INTEGER NOT NULL
) STRICT;

-- Legacy sources belong to Bot Main at version zero. Album members and
-- speech inputs can have a durable receipt before a submission exists.
WITH legacy(source_key, bot_id) AS (
    SELECT s.source_key, c.bot_id FROM submissions s JOIN sessions c ON c.id = s.session_id
    WHERE s.source_key IS NOT NULL AND s.source = 'user'
    UNION ALL SELECT source_key, bot_id FROM channel_commands
    UNION ALL SELECT source_key, bot_id FROM telegram_album_members
    UNION ALL SELECT source_key, bot_id FROM telegram_effects WHERE kind = 'stt'
)
INSERT INTO channel_receipts(source_hash, bot_id, platform, version)
SELECT dex_channel_source_hash(source_key), bot_id, substr(source_key, 1, instr(source_key, ':') - 1), 0
FROM legacy
WHERE source_key GLOB 'telegram:?*:?*' OR source_key GLOB 'feishu:?*:?*' OR source_key GLOB 'wechat:?*:?*'
ON CONFLICT(source_hash) DO NOTHING;

-- +goose Down
DROP TABLE channel_receipts;
DROP TABLE channel_targets;

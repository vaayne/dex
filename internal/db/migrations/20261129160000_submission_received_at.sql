-- +goose Up
-- received_at is the durable receipt time of an input. Staged channel input (a Telegram
-- album or speech note) keeps the time of its first stored platform receipt.
ALTER TABLE submissions ADD COLUMN received_at INTEGER NOT NULL DEFAULT 0;
UPDATE submissions SET received_at = created_at;
CREATE INDEX submissions_channel_ingress ON submissions (received_at)
WHERE producer = 'user' AND kind = 'message' AND reply_channel <> '' AND reply_peer <> '';
-- A command row stores its receipt time from now on. Zero marks an older command with no
-- known receipt time; it never selects a notification route.
ALTER TABLE channel_commands ADD COLUMN received_at INTEGER NOT NULL DEFAULT 0;
CREATE INDEX channel_commands_ingress ON channel_commands (bot_id, received_at) WHERE completed = 1 AND received_at > 0;

-- +goose Down
DROP INDEX channel_commands_ingress;
ALTER TABLE channel_commands DROP COLUMN received_at;
DROP INDEX submissions_channel_ingress;
ALTER TABLE submissions DROP COLUMN received_at;

-- +goose Up
-- The original Bot owns the archive. A delivery target never inherits that access.
ALTER TABLE event_subscriptions ADD COLUMN notify_bot_id TEXT REFERENCES bots(id) ON DELETE SET NULL;

-- Deleting a target must not redirect notifications to the archive owner.
-- +goose StatementBegin
CREATE TRIGGER stop_deleted_event_target BEFORE DELETE ON bots
BEGIN
    UPDATE event_batches SET settled_at = CAST(unixepoch('subsec') * 1000 AS INTEGER),
        last_error = 'notification target deleted', report_event_ids = NULL, report_reason = ''
    WHERE settled_at IS NULL AND subscription_id IN
        (SELECT id FROM event_subscriptions WHERE notify_bot_id = OLD.id);
    UPDATE event_subscriptions SET notify_bot_id = NULL, mode = 'collect', generation = generation + 1
    WHERE notify_bot_id = OLD.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER stop_deleted_event_target;
UPDATE event_subscriptions SET mode = 'collect', generation = generation + 1 WHERE notify_bot_id IS NOT NULL;
ALTER TABLE event_subscriptions DROP COLUMN notify_bot_id;

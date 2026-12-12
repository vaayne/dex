-- +goose Up
CREATE TABLE outbox_parts (
    outbox_id TEXT NOT NULL REFERENCES outbox_messages (id) ON DELETE CASCADE,
    part_index INTEGER NOT NULL CHECK (part_index >= 0),
    payload TEXT NOT NULL,
    delivered_at INTEGER,
    remote_id TEXT NOT NULL DEFAULT '',
    remote_kind TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (outbox_id, part_index)
) STRICT;

-- Read the next batch without scanning confirmed parts.
CREATE INDEX outbox_parts_pending
ON outbox_parts(outbox_id, part_index)
WHERE delivered_at IS NULL;

-- +goose StatementBegin
CREATE TRIGGER release_outbox_parts AFTER UPDATE OF status ON outbox_messages
WHEN NEW.status != 'pending'
BEGIN
    UPDATE outbox_messages
    SET remote_ids = coalesce(
        (SELECT json_group_array(json_object('id', p.remote_id, 'kind', p.remote_kind))
         FROM (SELECT remote_id, remote_kind FROM outbox_parts
               WHERE outbox_id = NEW.id AND delivered_at IS NOT NULL AND remote_id <> ''
               ORDER BY part_index) p),
        '[]'
    )
    WHERE id = NEW.id AND remote_ids = '[]'
      AND EXISTS (SELECT 1 FROM outbox_parts WHERE outbox_id = NEW.id AND delivered_at IS NOT NULL AND remote_id <> '');
    DELETE FROM outbox_parts WHERE outbox_id = NEW.id;
END;
-- +goose StatementEnd

-- Cancel only the file attached to this notification.
-- +goose StatementBegin
CREATE TRIGGER cancel_failed_notification_file AFTER UPDATE OF status ON outbox_messages
WHEN NEW.status = 'failed' AND NEW.kind != 'file'
BEGIN
    UPDATE outbox_messages
    SET status = 'failed', retry_at = 0, error = coalesce(nullif(NEW.error, ''), 'notification text failed')
    WHERE id = 'file:' || NEW.id AND kind = 'file' AND status = 'pending';
END;
-- +goose StatementEnd

-- +goose Down
-- Fail active multipart messages and retain their receipts before dropping the table.
UPDATE outbox_messages
SET status = 'failed', retry_at = 0, error = 'multipart delivery downgraded'
WHERE status = 'pending' AND rendered_message LIKE '{"multipart":%';
DROP TRIGGER IF EXISTS cancel_failed_notification_file;
DROP TRIGGER IF EXISTS release_outbox_parts;
DROP INDEX IF EXISTS outbox_parts_pending;
DROP TABLE IF EXISTS outbox_parts;

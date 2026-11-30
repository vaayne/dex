-- +goose Up
ALTER TABLE outbox_messages ADD COLUMN deliver_after INTEGER NOT NULL DEFAULT 0;

CREATE TABLE notification_settings (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    quiet_hours_start TEXT NOT NULL DEFAULT '',
    quiet_hours_end TEXT NOT NULL DEFAULT '',
    quiet_hours_timezone TEXT NOT NULL DEFAULT ''
) STRICT;
INSERT INTO notification_settings (id) VALUES (1);

-- +goose Down
DROP TABLE notification_settings;
ALTER TABLE outbox_messages DROP COLUMN deliver_after;

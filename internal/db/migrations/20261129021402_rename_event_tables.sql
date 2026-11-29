-- +goose Up
-- SQLite rewrites foreign key references, including the Timeline and resolved waits.
ALTER TABLE task_source_events RENAME TO events;
ALTER TABLE task_source_receipts RENAME TO event_receipts;
ALTER TABLE task_source_holds RENAME TO event_holds;
DROP INDEX task_source_holds_open;
CREATE INDEX event_holds_open ON event_holds(held_at) WHERE decision IS NULL;

-- +goose Down
ALTER TABLE events RENAME TO task_source_events;
ALTER TABLE event_receipts RENAME TO task_source_receipts;
ALTER TABLE event_holds RENAME TO task_source_holds;
DROP INDEX event_holds_open;
CREATE INDEX task_source_holds_open ON task_source_holds(held_at) WHERE decision IS NULL;

-- +goose Up
-- seen_at is when the Owner last saw the Session. A turn that ended after it is unread.
-- Existing Sessions count as seen, so an upgrade does not mark old turns unread.
ALTER TABLE sessions ADD COLUMN seen_at INTEGER NOT NULL DEFAULT 0;
UPDATE sessions SET seen_at = CAST(unixepoch('subsec') * 1000 AS INTEGER);

-- +goose Down
ALTER TABLE sessions DROP COLUMN seen_at;

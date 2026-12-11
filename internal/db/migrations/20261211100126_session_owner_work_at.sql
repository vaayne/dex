-- +goose Up
-- The last explicit history open or Continue. Web messages already have their own timestamps.
ALTER TABLE sessions ADD COLUMN owner_work_at INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE sessions DROP COLUMN owner_work_at;

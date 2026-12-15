-- +goose Up
-- Count automatic Main-initiated resumes per delivery generation and milestone so
-- repeated attention escalates to the Owner instead of looping.
ALTER TABLE tasks ADD COLUMN auto_resumes INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE tasks DROP COLUMN auto_resumes;

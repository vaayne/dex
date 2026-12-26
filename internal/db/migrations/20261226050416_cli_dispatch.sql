-- +goose Up
-- Old claims without an answer can have side effects. Only new claims start unsent.
ALTER TABLE cli_attempts ADD COLUMN unsent INTEGER NOT NULL DEFAULT 0 CHECK (unsent IN (0, 1));
ALTER TABLE runner_pairing ADD COLUMN pairing_changed_at INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE runner_pairing DROP COLUMN pairing_changed_at;
ALTER TABLE cli_attempts DROP COLUMN unsent;

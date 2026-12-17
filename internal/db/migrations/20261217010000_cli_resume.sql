-- +goose Up
ALTER TABLE cli_attempts ADD COLUMN resume TEXT NOT NULL DEFAULT '';

-- +goose StatementBegin
CREATE TRIGGER end_cli_wait AFTER UPDATE OF status, stop_requested ON submissions
WHEN NEW.status <> 'pending' OR NEW.stop_requested <> 0
BEGIN
  UPDATE cli_attempts SET resume = '', failure = coalesce(NEW.reason, 'stopped')
  WHERE submission_id = NEW.id AND resume <> '';
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER end_cli_wait;
ALTER TABLE cli_attempts DROP COLUMN resume;

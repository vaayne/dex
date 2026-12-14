-- +goose Up
-- Dex queues an attachment only with its notification. A file snapshot without one
-- can never be sent, so remove it and the trigger that released it.
DELETE FROM outbox_files WHERE outbox_id IS NULL;
DROP TRIGGER release_unanswered_outbox_files;

-- +goose Down
-- +goose StatementBegin
CREATE TRIGGER release_unanswered_outbox_files AFTER UPDATE OF status ON submissions
WHEN NEW.status = 'unanswered'
BEGIN DELETE FROM outbox_files WHERE submission_id = NEW.id AND outbox_id IS NULL; END;
-- +goose StatementEnd

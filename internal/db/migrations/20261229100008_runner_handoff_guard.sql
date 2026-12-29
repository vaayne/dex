-- +goose Up
-- Assignments from the preview have no evidence of a clean handoff.
UPDATE resource_grants SET revoked_at=CAST(unixepoch('subsec')*1000 AS INTEGER)
WHERE kind='runner' AND revoked_at IS NULL;

DELETE FROM runner_pairing
WHERE EXISTS (SELECT 1 FROM runners WHERE id=runner_pairing.runner_id AND cleanup_required=1);

-- +goose StatementBegin
CREATE TRIGGER require_runner_handoff_cleanup BEFORE INSERT ON resource_grants
WHEN NEW.kind='runner' AND NEW.revoked_at IS NULL
BEGIN
    SELECT RAISE(ABORT,'runner handoff requires verified cleanup');
END;
-- +goose StatementEnd

-- +goose Down
CREATE TEMP TABLE reject_runner_handoff_downgrade (blocked INTEGER CHECK (blocked=0)) STRICT;
INSERT INTO reject_runner_handoff_downgrade SELECT 1 FROM users WHERE id<>'owner';
DROP TABLE reject_runner_handoff_downgrade;
DROP TRIGGER require_runner_handoff_cleanup;

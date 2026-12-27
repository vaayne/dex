-- +goose Up
-- All writers must revoke grants before changing where private messages go.
-- +goose StatementBegin
CREATE TRIGGER pin_shared_provider BEFORE UPDATE OF api,base_url ON providers
WHEN (OLD.api IS NOT NEW.api OR OLD.base_url IS NOT NEW.base_url)
    AND EXISTS (SELECT 1 FROM resource_grants
        WHERE kind='provider' AND resource_id=OLD.id AND revoked_at IS NULL)
BEGIN
    SELECT RAISE(ABORT,'revoke provider grants before changing the endpoint or protocol');
END;
-- +goose StatementEnd

-- +goose Down
CREATE TEMP TABLE reject_provider_downgrade (blocked INTEGER CHECK (blocked=0)) STRICT;
INSERT INTO reject_provider_downgrade SELECT active FROM enrolled_accounts;
DROP TABLE reject_provider_downgrade;
DROP TRIGGER pin_shared_provider;

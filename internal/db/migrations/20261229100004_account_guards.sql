-- +goose Up
CREATE VIEW enrolled_accounts AS
SELECT 1 AS active WHERE EXISTS (SELECT 1 FROM user_tokens)
    OR EXISTS (SELECT 1 FROM users WHERE id<>'owner');

-- The old CLI reads this table without starting the server or running migrations.
DELETE FROM access_token WHERE EXISTS (SELECT 1 FROM enrolled_accounts);
-- +goose StatementBegin
CREATE TRIGGER retire_token AFTER INSERT ON user_tokens
BEGIN
    DELETE FROM access_token;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER retire_token_for_member AFTER INSERT ON users WHEN NEW.id<>'owner'
BEGIN
    DELETE FROM access_token;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER reject_legacy_token BEFORE INSERT ON access_token
WHEN EXISTS (SELECT 1 FROM enrolled_accounts)
BEGIN
    SELECT RAISE(ABORT,'account database requires an account-aware server');
END;
-- +goose StatementEnd

-- The legacy server always seeds the default Bot before it accepts requests.
-- BEFORE INSERT runs even when ON CONFLICT DO NOTHING finds the existing Bot.
-- +goose StatementBegin
CREATE TRIGGER reject_legacy_start BEFORE INSERT ON bots
WHEN NEW.id='default' AND EXISTS (SELECT 1 FROM enrolled_accounts)
BEGIN
    SELECT RAISE(ABORT,'account database requires an account-aware server');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER grant_available_runner BEFORE INSERT ON resource_grants
WHEN NEW.kind='runner' AND NEW.revoked_at IS NULL AND (
    NOT EXISTS (SELECT 1 FROM runners WHERE id=NEW.resource_id AND kind='runner'
        AND shareable=1 AND cleanup_required=0 AND owner_id<>NEW.user_id)
    OR EXISTS (SELECT 1 FROM resource_grants WHERE kind='runner'
        AND resource_id=NEW.resource_id AND revoked_at IS NULL))
BEGIN
    SELECT RAISE(ABORT,'runner is unavailable');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER keep_grant_identity BEFORE UPDATE ON resource_grants
WHEN NEW.kind<>OLD.kind OR NEW.resource_id<>OLD.resource_id OR NEW.user_id<>OLD.user_id
    OR (OLD.revoked_at IS NOT NULL AND NEW.revoked_at IS NULL)
BEGIN
    SELECT RAISE(ABORT,'issue a new grant');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER prevent_assignment_replacement BEFORE INSERT ON resource_grants
WHEN EXISTS (SELECT 1 FROM resource_grants WHERE id=NEW.id AND kind='runner' AND revoked_at IS NULL)
BEGIN
    SELECT RAISE(ABORT,'revoke the runner assignment first');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER retain_assignment BEFORE DELETE ON resource_grants
WHEN OLD.kind='runner' AND OLD.revoked_at IS NULL
BEGIN
    SELECT RAISE(ABORT,'revoke the runner assignment first');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER quarantine_runner AFTER UPDATE OF revoked_at ON resource_grants
WHEN OLD.kind='runner' AND OLD.revoked_at IS NULL AND NEW.revoked_at IS NOT NULL
BEGIN
    UPDATE runners SET cleanup_required=1 WHERE id=OLD.resource_id;
END;
-- +goose StatementEnd
UPDATE resource_grants SET revoked_at=unixepoch()*1000
WHERE kind='runner' AND revoked_at IS NULL AND NOT EXISTS (
    SELECT 1 FROM runners WHERE id=resource_id AND cleanup_required=0);

CREATE VIEW reserved_runners AS
SELECT id FROM runners WHERE cleanup_required=1
UNION ALL SELECT resource_id FROM resource_grants WHERE kind='runner' AND revoked_at IS NULL;
-- +goose StatementBegin
CREATE TRIGGER retain_runner BEFORE DELETE ON runners
WHEN EXISTS (SELECT 1 FROM reserved_runners WHERE id=OLD.id)
BEGIN
    SELECT RAISE(ABORT,'runner requires cleanup');
END;
-- +goose StatementEnd
-- No service can verify cleanup yet. Keep the ID and quarantine until one can.
-- +goose StatementBegin
CREATE TRIGGER keep_runner_quarantine BEFORE UPDATE OF id,cleanup_required ON runners
WHEN (OLD.cleanup_required=1 AND NEW.cleanup_required=0)
    OR (OLD.id<>NEW.id AND EXISTS (SELECT 1 FROM reserved_runners WHERE id=OLD.id))
BEGIN
    SELECT RAISE(ABORT,'runner requires cleanup');
END;
-- +goose StatementEnd
-- SQLite REPLACE can skip DELETE triggers.
-- +goose StatementBegin
CREATE TRIGGER prevent_runner_replacement BEFORE INSERT ON runners
WHEN EXISTS (SELECT 1 FROM reserved_runners WHERE id=NEW.id)
BEGIN
    SELECT RAISE(ABORT,'runner requires cleanup');
END;
-- +goose StatementEnd

-- Polymorphic grants have no foreign key to the resource. Expire stale grants
-- on creation, including replacement and IDs deleted before this migration.
-- +goose StatementBegin
CREATE TRIGGER fresh_bot_grants AFTER INSERT ON bots
BEGIN
    UPDATE resource_grants SET revoked_at=unixepoch()*1000
    WHERE kind='bot' AND resource_id=NEW.id AND revoked_at IS NULL;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER fresh_provider_grants AFTER INSERT ON providers
BEGIN
    UPDATE resource_grants SET revoked_at=unixepoch()*1000
    WHERE kind='provider' AND resource_id=NEW.id AND revoked_at IS NULL;
END;
-- +goose StatementEnd

-- +goose Down
CREATE TEMP TABLE reject_legacy_access (blocked INTEGER CHECK (blocked=0)) STRICT;
INSERT INTO reject_legacy_access SELECT 1 FROM users WHERE id<>'owner';
DROP TABLE reject_legacy_access;
DROP TRIGGER fresh_provider_grants;
DROP TRIGGER fresh_bot_grants;
DROP TRIGGER prevent_runner_replacement;
DROP TRIGGER keep_runner_quarantine;
DROP TRIGGER retain_runner;
DROP VIEW reserved_runners;
DROP TRIGGER quarantine_runner;
DROP TRIGGER retain_assignment;
DROP TRIGGER prevent_assignment_replacement;
DROP TRIGGER keep_grant_identity;
DROP TRIGGER grant_available_runner;
DROP TRIGGER reject_legacy_start;
DROP TRIGGER reject_legacy_token;
DROP TRIGGER retire_token_for_member;
DROP TRIGGER retire_token;
DROP VIEW enrolled_accounts;

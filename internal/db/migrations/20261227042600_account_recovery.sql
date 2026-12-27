-- +goose Up
ALTER TABLE users ADD COLUMN auth_epoch INTEGER NOT NULL DEFAULT 1;
ALTER TABLE user_tokens ADD COLUMN auth_epoch INTEGER NOT NULL DEFAULT 1;
ALTER TABLE user_tokens ADD COLUMN expires_at INTEGER;
ALTER TABLE account_claims ADD COLUMN auth_epoch INTEGER NOT NULL DEFAULT 1;

CREATE TABLE account_recovery (
    user_id TEXT PRIMARY KEY NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    digest BLOB NOT NULL UNIQUE,
    expires_at INTEGER NOT NULL
) STRICT;

-- +goose StatementBegin
CREATE TRIGGER invalidate_account_login AFTER UPDATE OF auth_epoch ON users
WHEN OLD.auth_epoch <> NEW.auth_epoch
BEGIN
    UPDATE user_tokens SET revoked_at=CAST(unixepoch('subsec')*1000 AS INTEGER)
    WHERE user_id=NEW.id AND revoked_at IS NULL;
    DELETE FROM account_claims WHERE issued_by=NEW.id;
END;
-- +goose StatementEnd

CREATE TABLE account_enrollment (
    id INTEGER PRIMARY KEY CHECK(id=1)
) STRICT;

INSERT INTO account_enrollment(id)
SELECT 1 WHERE EXISTS (SELECT 1 FROM enrolled_accounts)
    OR EXISTS (SELECT 1 FROM audit_events WHERE kind='user' AND action='initialize');

DROP TRIGGER retire_token;
DROP TRIGGER retire_token_for_member;
DROP TRIGGER reject_legacy_token;
DROP TRIGGER reject_legacy_start;
DROP VIEW enrolled_accounts;

DELETE FROM access_token WHERE EXISTS (SELECT 1 FROM account_enrollment);

-- +goose StatementBegin
CREATE TRIGGER retire_token AFTER INSERT ON user_tokens
BEGIN
    INSERT OR IGNORE INTO account_enrollment(id) VALUES(1);
    DELETE FROM access_token;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER retire_token_for_member AFTER INSERT ON users WHEN NEW.id<>'owner'
BEGIN
    INSERT OR IGNORE INTO account_enrollment(id) VALUES(1);
    DELETE FROM access_token;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER reject_legacy_token BEFORE INSERT ON access_token
WHEN EXISTS (SELECT 1 FROM account_enrollment)
BEGIN
    SELECT RAISE(ABORT,'account database requires an account-aware server');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER reject_legacy_start BEFORE INSERT ON bots
WHEN NEW.id='default' AND EXISTS (SELECT 1 FROM account_enrollment)
BEGIN
    SELECT RAISE(ABORT,'account database requires an account-aware server');
END;
-- +goose StatementEnd

-- +goose Down
-- An enrolled directory can only roll back by restoring a matching backup.
CREATE TEMP TABLE reject_account_downgrade (blocked INTEGER CHECK (blocked=0)) STRICT;
INSERT INTO reject_account_downgrade SELECT id FROM account_enrollment;
DROP TABLE reject_account_downgrade;

DROP TRIGGER invalidate_account_login;
DROP TRIGGER retire_token;
DROP TRIGGER retire_token_for_member;
DROP TRIGGER reject_legacy_token;
DROP TRIGGER reject_legacy_start;
DROP TABLE account_enrollment;
DROP TABLE account_recovery;
ALTER TABLE account_claims DROP COLUMN auth_epoch;
ALTER TABLE user_tokens DROP COLUMN expires_at;
ALTER TABLE user_tokens DROP COLUMN auth_epoch;
ALTER TABLE users DROP COLUMN auth_epoch;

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

-- +goose Up
CREATE TABLE users (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    role TEXT NOT NULL CHECK (role IN ('admin','user')),
    default_bot_id TEXT NOT NULL,
    disabled_at INTEGER,
    created_at INTEGER NOT NULL
) STRICT;
INSERT INTO users(id,name,role,default_bot_id,created_at)
VALUES ('owner','Owner','admin','default',unixepoch()*1000);

-- +goose StatementBegin
CREATE TRIGGER keep_admin AFTER UPDATE OF role, disabled_at ON users
WHEN NOT EXISTS (SELECT 1 FROM users WHERE role='admin' AND disabled_at IS NULL)
BEGIN
    SELECT RAISE(ABORT,'cannot disable the last admin');
END;
-- +goose StatementEnd

-- Retain account IDs for ownership and audit history.
-- +goose StatementBegin
CREATE TRIGGER retain_users BEFORE DELETE ON users
BEGIN
    SELECT RAISE(ABORT,'disable the account instead');
END;
-- +goose StatementEnd

CREATE TABLE user_tokens (
    digest BLOB PRIMARY KEY CHECK(length(digest)=32),
    user_id TEXT NOT NULL REFERENCES users(id),
    created_at INTEGER NOT NULL,
    revoked_at INTEGER
) STRICT;
CREATE INDEX user_tokens_user ON user_tokens(user_id);

ALTER TABLE bots ADD COLUMN owner_id TEXT NOT NULL DEFAULT 'owner';
ALTER TABLE bots ADD COLUMN shareable INTEGER NOT NULL DEFAULT 0 CHECK(shareable IN (0,1));
CREATE INDEX bots_owner ON bots(owner_id);
ALTER TABLE providers ADD COLUMN owner_id TEXT NOT NULL DEFAULT 'owner';
ALTER TABLE providers ADD COLUMN shareable INTEGER NOT NULL DEFAULT 0 CHECK(shareable IN (0,1));
CREATE INDEX providers_owner ON providers(owner_id);
ALTER TABLE runners ADD COLUMN owner_id TEXT NOT NULL DEFAULT 'owner';
ALTER TABLE runners ADD COLUMN shareable INTEGER NOT NULL DEFAULT 0 CHECK(shareable IN (0,1));
CREATE INDEX runners_owner ON runners(owner_id);
ALTER TABLE bots ADD COLUMN deleted_at INTEGER;
ALTER TABLE providers ADD COLUMN builtin_id TEXT NOT NULL DEFAULT '';
UPDATE providers SET builtin_id=CASE WHEN legacy_route<>'' THEN legacy_route ELSE id END
WHERE api='' OR legacy_route<>'';
ALTER TABLE runners ADD COLUMN cleanup_required INTEGER NOT NULL DEFAULT 0 CHECK(cleanup_required IN (0,1));

CREATE TABLE bot_workspaces (
    user_id TEXT NOT NULL REFERENCES users(id),
    bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    runtime_id TEXT NOT NULL UNIQUE,
    PRIMARY KEY(user_id,bot_id)
) STRICT;
INSERT INTO bot_workspaces SELECT owner_id,id,id FROM bots;

-- +goose StatementBegin
CREATE TRIGGER bot_owner_workspace AFTER INSERT ON bots
BEGIN
    INSERT INTO bot_workspaces(user_id,bot_id,runtime_id) VALUES(NEW.owner_id,NEW.id,NEW.id);
END;
-- +goose StatementEnd

CREATE TABLE resource_grants (
    id INTEGER PRIMARY KEY,
    kind TEXT NOT NULL CHECK(kind IN ('bot','provider','runner')),
    resource_id TEXT NOT NULL,
    user_id TEXT NOT NULL REFERENCES users(id),
    granted_by TEXT NOT NULL REFERENCES users(id),
    created_at INTEGER NOT NULL,
    revoked_at INTEGER
) STRICT;
CREATE UNIQUE INDEX active_grant ON resource_grants(kind,resource_id,user_id) WHERE revoked_at IS NULL;
CREATE UNIQUE INDEX exclusive_runner ON resource_grants(resource_id) WHERE kind='runner' AND revoked_at IS NULL;
CREATE INDEX grants_by_user ON resource_grants(user_id,kind) WHERE revoked_at IS NULL;

CREATE TABLE audit_events (
    id INTEGER PRIMARY KEY,
    actor_id TEXT NOT NULL REFERENCES users(id),
    user_id TEXT NOT NULL REFERENCES users(id),
    action TEXT NOT NULL,
    kind TEXT NOT NULL,
    resource_id TEXT NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;

-- +goose Down
-- Restore a pre-upgrade backup. Older builds cannot enforce account boundaries.
CREATE TEMP TABLE reject_account_downgrade (blocked INTEGER CHECK (blocked=0)) STRICT;
INSERT INTO reject_account_downgrade SELECT 1 WHERE EXISTS (SELECT 1 FROM users WHERE id <> 'owner')
    OR EXISTS (SELECT 1 FROM user_tokens) OR EXISTS (SELECT 1 FROM bots WHERE deleted_at IS NOT NULL);
DROP TABLE reject_account_downgrade;
DROP TRIGGER bot_owner_workspace;
DROP TABLE audit_events;
DROP TABLE resource_grants;
DROP TABLE bot_workspaces;
DROP TABLE user_tokens;
DROP TABLE users;
ALTER TABLE bots DROP COLUMN deleted_at;
ALTER TABLE providers DROP COLUMN builtin_id;
ALTER TABLE runners DROP COLUMN cleanup_required;
DROP INDEX bots_owner;
ALTER TABLE bots DROP COLUMN shareable;
ALTER TABLE bots DROP COLUMN owner_id;
DROP INDEX providers_owner;
ALTER TABLE providers DROP COLUMN shareable;
ALTER TABLE providers DROP COLUMN owner_id;
DROP INDEX runners_owner;
ALTER TABLE runners DROP COLUMN shareable;
ALTER TABLE runners DROP COLUMN owner_id;

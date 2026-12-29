-- +goose Up
ALTER TABLE system_settings ADD COLUMN require_owner_auth INTEGER NOT NULL DEFAULT 0
    CHECK (require_owner_auth IN (0, 1));
UPDATE system_settings SET require_owner_auth = 1
WHERE preview_domain <> '' OR preview_console <> '';
ALTER TABLE system_settings DROP COLUMN preview_domain;
ALTER TABLE system_settings DROP COLUMN preview_console;

-- +goose Down
-- An older binary cannot enforce the stored requirement. Restore a pre-upgrade backup
-- with token authentication enabled if the requirement was set.
CREATE TEMP TABLE owner_auth_downgrade_guard (
    required INTEGER CONSTRAINT owner_auth_downgrade_guard CHECK (required = 0)
) STRICT;
INSERT INTO owner_auth_downgrade_guard SELECT require_owner_auth FROM system_settings;
DROP TABLE owner_auth_downgrade_guard;
ALTER TABLE system_settings ADD COLUMN preview_domain TEXT NOT NULL DEFAULT '';
ALTER TABLE system_settings ADD COLUMN preview_console TEXT NOT NULL DEFAULT '';
ALTER TABLE system_settings DROP COLUMN require_owner_auth;

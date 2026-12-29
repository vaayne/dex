-- +goose Up
CREATE TABLE account_preferences (
    user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    provider_groups TEXT NOT NULL DEFAULT '[]',
    context_window INTEGER,
    quiet_hours_start TEXT NOT NULL DEFAULT '',
    quiet_hours_end TEXT NOT NULL DEFAULT '',
    quiet_hours_timezone TEXT NOT NULL DEFAULT ''
) STRICT;

CREATE TABLE account_deleted_providers (
    provider_id TEXT PRIMARY KEY,
    last_created_at INTEGER NOT NULL
) STRICT;

INSERT INTO account_preferences(user_id, provider_groups, context_window, quiet_hours_start, quiet_hours_end, quiet_hours_timezone)
SELECT 'owner', s.provider_groups, s.context_window, n.quiet_hours_start, n.quiet_hours_end, n.quiet_hours_timezone
FROM system_settings s CROSS JOIN notification_settings n
WHERE s.id = 1 AND n.id = 1 AND EXISTS (SELECT 1 FROM account_enrollment);

-- +goose Down
CREATE TEMP TABLE reject_personal_settings_downgrade (blocked INTEGER CHECK (blocked = 0)) STRICT;
INSERT INTO reject_personal_settings_downgrade SELECT 1 FROM users WHERE id<>'owner';
DROP TABLE reject_personal_settings_downgrade;

UPDATE system_settings
SET (provider_groups, context_window) = (
    SELECT provider_groups, context_window FROM account_preferences WHERE user_id='owner'
)
WHERE id=1 AND EXISTS (SELECT 1 FROM account_preferences WHERE user_id='owner');

UPDATE notification_settings
SET (quiet_hours_start, quiet_hours_end, quiet_hours_timezone) = (
    SELECT quiet_hours_start, quiet_hours_end, quiet_hours_timezone FROM account_preferences WHERE user_id='owner'
)
WHERE id=1 AND EXISTS (SELECT 1 FROM account_preferences WHERE user_id='owner');

DROP TABLE account_deleted_providers;
DROP TABLE account_preferences;

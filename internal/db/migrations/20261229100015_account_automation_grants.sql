-- +goose Up
ALTER TABLE automations ADD COLUMN account_grant TEXT NOT NULL DEFAULT '';
ALTER TABLE automation_runs ADD COLUMN account_grant TEXT NOT NULL DEFAULT '';

-- +goose Down
CREATE TEMP TABLE reject_account_automation_downgrade (blocked INTEGER CHECK (blocked = 0)) STRICT;
INSERT INTO reject_account_automation_downgrade SELECT 1 FROM users WHERE id<>'owner';
DROP TABLE reject_account_automation_downgrade;

ALTER TABLE automation_runs DROP COLUMN account_grant;
ALTER TABLE automations DROP COLUMN account_grant;

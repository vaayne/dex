-- +goose Up
ALTER TABLE user_tokens ADD COLUMN device_session INTEGER NOT NULL DEFAULT 0 CHECK(device_session IN (0,1));

-- +goose Down
CREATE TEMP TABLE reject_device_session_downgrade (blocked INTEGER CHECK (blocked=0)) STRICT;
INSERT INTO reject_device_session_downgrade SELECT 1 FROM users WHERE id<>'owner';
DROP TABLE reject_device_session_downgrade;
ALTER TABLE user_tokens DROP COLUMN device_session;

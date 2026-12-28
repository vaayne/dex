-- +goose Up
-- Preserve the enrollment receipt if the Runner is deleted. Otherwise an
-- existing Session could silently lose the authorization check for that Runner.
CREATE TABLE account_session_runner_bindings (
    session_id INTEGER PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
    runner_enrollment TEXT NOT NULL CHECK (runner_enrollment <> '')
) STRICT;
CREATE TABLE account_runner_workspaces (
    user_id TEXT NOT NULL REFERENCES users(id),
    bot_id TEXT NOT NULL REFERENCES bots(id),
    runner_id TEXT NOT NULL REFERENCES runners(id) ON DELETE CASCADE,
    runner_enrollment TEXT NOT NULL,
    cwd TEXT NOT NULL,
    PRIMARY KEY (user_id, bot_id, runner_id)
) STRICT;

-- +goose Down
CREATE TEMP TABLE reject_account_session_runner_downgrade (blocked INTEGER CHECK (blocked = 0)) STRICT;
INSERT INTO reject_account_session_runner_downgrade SELECT 1 FROM users WHERE id<>'owner';
DROP TABLE reject_account_session_runner_downgrade;
DROP TABLE account_runner_workspaces;
DROP TABLE account_session_runner_bindings;

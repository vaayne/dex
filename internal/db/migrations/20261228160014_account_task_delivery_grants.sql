-- +goose Up
CREATE TABLE task_delivery_grants (
    task_id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL,
    generation INTEGER NOT NULL,
    grant TEXT NOT NULL CHECK (grant != ''),
    FOREIGN KEY (user_id, task_id) REFERENCES tasks(user_id, id) ON DELETE CASCADE
) STRICT;

-- +goose Down
CREATE TEMP TABLE reject_task_delivery_grant_downgrade (blocked INTEGER CHECK (blocked = 0)) STRICT;
INSERT INTO reject_task_delivery_grant_downgrade SELECT 1 FROM users WHERE id<>'owner';
DROP TABLE reject_task_delivery_grant_downgrade;

DROP TABLE task_delivery_grants;

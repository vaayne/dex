-- +goose Up
ALTER TABLE tasks ADD COLUMN user_id TEXT NOT NULL DEFAULT 'owner';
ALTER TABLE automations ADD COLUMN user_id TEXT NOT NULL DEFAULT 'owner';
ALTER TABLE dreams ADD COLUMN user_id TEXT NOT NULL DEFAULT 'owner';
ALTER TABLE operations ADD COLUMN user_id TEXT NOT NULL DEFAULT 'owner';
CREATE INDEX tasks_by_user ON tasks(user_id,updated_at DESC,id DESC);
CREATE INDEX automations_by_user ON automations(user_id,bot_id);
CREATE INDEX dreams_by_user ON dreams(user_id,bot_id);

CREATE TABLE personal_prompts (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL COLLATE NOCASE,
    body TEXT NOT NULL,
    user_id TEXT NOT NULL DEFAULT 'owner' REFERENCES users(id),
    UNIQUE(user_id,name)
) STRICT;
INSERT INTO personal_prompts(id,name,body) SELECT id,name,body FROM prompts;
DROP TABLE prompts;
ALTER TABLE personal_prompts RENAME TO prompts;

-- +goose Down
CREATE TEMP TABLE reject_private_records (blocked INTEGER CHECK (blocked=0)) STRICT;
INSERT INTO reject_private_records SELECT 1 WHERE EXISTS (SELECT 1 FROM users WHERE id<>'owner');
DROP TABLE reject_private_records;
CREATE TABLE original_prompts (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL COLLATE NOCASE UNIQUE,
    body TEXT NOT NULL
) STRICT;
INSERT INTO original_prompts SELECT id,name,body FROM prompts;
DROP TABLE prompts;
ALTER TABLE original_prompts RENAME TO prompts;
DROP INDEX dreams_by_user;
DROP INDEX automations_by_user;
DROP INDEX tasks_by_user;
ALTER TABLE operations DROP COLUMN user_id;
ALTER TABLE dreams DROP COLUMN user_id;
ALTER TABLE automations DROP COLUMN user_id;
ALTER TABLE tasks DROP COLUMN user_id;

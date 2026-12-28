-- +goose Up
CREATE TABLE owned_prompts (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL COLLATE NOCASE,
    body TEXT NOT NULL,
    user_id TEXT NOT NULL REFERENCES users(id),
    UNIQUE(user_id,name)
) STRICT;
INSERT INTO owned_prompts(id,name,body,user_id) SELECT id,name,body,user_id FROM prompts;
DROP TABLE prompts;
ALTER TABLE owned_prompts RENAME TO prompts;

-- +goose Down
CREATE TEMP TABLE reject_prompt_downgrade (blocked INTEGER CHECK (blocked=0)) STRICT;
INSERT INTO reject_prompt_downgrade SELECT 1 FROM users WHERE id<>'owner';
DROP TABLE reject_prompt_downgrade;
CREATE TABLE prompts_with_default_owner (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL COLLATE NOCASE,
    body TEXT NOT NULL,
    user_id TEXT NOT NULL DEFAULT 'owner' REFERENCES users(id),
    UNIQUE(user_id,name)
) STRICT;
INSERT INTO prompts_with_default_owner(id,name,body,user_id) SELECT id,name,body,user_id FROM prompts;
DROP TABLE prompts;
ALTER TABLE prompts_with_default_owner RENAME TO prompts;

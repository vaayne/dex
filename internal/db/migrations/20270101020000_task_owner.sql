-- +goose Up
-- NULL preserves the effective assignee of legacy Tasks until reassignment.
ALTER TABLE tasks ADD COLUMN owner_bot_id TEXT REFERENCES bots(id)
    CHECK (project_id IS NULL OR owner_bot_id IS NULL);

-- +goose Down
ALTER TABLE tasks DROP COLUMN owner_bot_id;

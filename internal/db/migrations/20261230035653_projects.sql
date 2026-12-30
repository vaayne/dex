-- +goose Up
ALTER TABLE sessions ADD COLUMN project_id TEXT
    REFERENCES projects(id) DEFERRABLE INITIALLY DEFERRED
    CHECK (channel_key <> 'main' OR project_id IS NULL);
CREATE UNIQUE INDEX sessions_project_pair ON sessions(project_id, id);

CREATE TABLE projects (
    id              TEXT PRIMARY KEY CHECK (length(id) > 0),
    name            TEXT NOT NULL CHECK (length(trim(name)) > 0),
    icon            TEXT NOT NULL DEFAULT '',
    description     TEXT NOT NULL DEFAULT '',
    instructions    TEXT NOT NULL DEFAULT '',
    main_session_id INTEGER NOT NULL,
    creation_hash   BLOB NOT NULL,
    workdir         TEXT CHECK (workdir IS NULL OR json_valid(workdir)),
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    FOREIGN KEY (id, main_session_id) REFERENCES sessions(project_id, id)
) STRICT;

ALTER TABLE tasks ADD COLUMN project_id TEXT REFERENCES projects(id);
ALTER TABLE automations ADD COLUMN project_id TEXT REFERENCES projects(id);

CREATE INDEX tasks_project_activity
    ON tasks(project_id, updated_at DESC, id DESC);
CREATE INDEX automations_project_created
    ON automations(project_id, created_at, id);

-- +goose StatementBegin
CREATE TRIGGER project_main_fixed BEFORE UPDATE OF id, main_session_id ON projects
BEGIN
    SELECT RAISE(ABORT, 'project main is immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER project_session_fixed BEFORE UPDATE OF bot_id, channel_key, project_id, parent_id, forked_from ON sessions
WHEN EXISTS (SELECT 1 FROM projects WHERE id = OLD.project_id AND main_session_id = OLD.id)
AND (NEW.bot_id <> OLD.bot_id OR NEW.channel_key <> OLD.channel_key OR NEW.project_id IS NOT OLD.project_id
     OR NEW.parent_id IS NOT NULL OR NEW.forked_from IS NOT NULL)
BEGIN
    SELECT RAISE(ABORT, 'project session is immutable');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER project_session_fixed;
DROP TRIGGER project_main_fixed;
DROP INDEX automations_project_created;
DROP INDEX tasks_project_activity;
ALTER TABLE automations DROP COLUMN project_id;
ALTER TABLE tasks DROP COLUMN project_id;
DELETE FROM projects;
DROP TABLE projects;
DROP INDEX sessions_project_pair;
ALTER TABLE sessions DROP COLUMN project_id;

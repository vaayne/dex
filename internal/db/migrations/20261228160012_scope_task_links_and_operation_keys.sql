-- +goose Up
CREATE TEMP TABLE reject_ambiguous_task_user (violation INTEGER CHECK (violation=0)) STRICT;
INSERT INTO reject_ambiguous_task_user
SELECT 1 WHERE EXISTS (
    SELECT 1 FROM tasks t LEFT JOIN users u ON u.id=t.user_id
    LEFT JOIN sessions c ON c.id=t.responsible_session_id
    WHERE u.id IS NULL OR (t.responsible_session_id IS NOT NULL AND
        (c.id IS NULL OR t.user_id<>c.user_id))
) OR EXISTS (
    SELECT 1 FROM task_sessions l LEFT JOIN tasks t ON t.id=l.task_id
    LEFT JOIN sessions c ON c.id=l.session_id
    WHERE t.id IS NULL OR c.id IS NULL OR t.user_id<>c.user_id
) OR EXISTS (
    SELECT 1 FROM task_inputs i LEFT JOIN tasks t ON t.id=i.task_id
    LEFT JOIN submissions s ON s.id=i.submission_id
    LEFT JOIN sessions c ON c.id=s.session_id
    WHERE t.id IS NULL OR c.id IS NULL OR t.user_id<>c.user_id
);
DROP TABLE reject_ambiguous_task_user;

CREATE UNIQUE INDEX task_user_identity ON tasks (user_id,id);
CREATE UNIQUE INDEX session_user_identity ON sessions (user_id,id);

CREATE TABLE task_sessions_scoped (
    task_id TEXT NOT NULL,
    session_id INTEGER NOT NULL,
    linked_at INTEGER NOT NULL,
    user_id TEXT NOT NULL REFERENCES users(id),
    PRIMARY KEY (task_id,session_id),
    FOREIGN KEY (user_id,task_id) REFERENCES tasks (user_id,id),
    FOREIGN KEY (user_id,session_id) REFERENCES sessions (user_id,id) ON DELETE CASCADE
) STRICT;
INSERT INTO task_sessions_scoped (task_id,session_id,linked_at,user_id)
SELECT l.task_id,l.session_id,l.linked_at,t.user_id FROM task_sessions l JOIN tasks t ON t.id=l.task_id;
DROP TABLE task_sessions;
ALTER TABLE task_sessions_scoped RENAME TO task_sessions;
CREATE INDEX task_sessions_session ON task_sessions (session_id);

CREATE TABLE task_inputs_scoped (
    submission_id TEXT PRIMARY KEY REFERENCES submissions (id) ON DELETE CASCADE,
    task_id TEXT NOT NULL,
    generation INTEGER NOT NULL DEFAULT 0,
    user_id TEXT NOT NULL REFERENCES users(id),
    FOREIGN KEY (user_id,task_id) REFERENCES tasks (user_id,id)
) STRICT;


INSERT INTO task_inputs_scoped (submission_id,task_id,generation,user_id)
SELECT i.submission_id,i.task_id,i.generation,t.user_id FROM task_inputs i JOIN tasks t ON t.id=i.task_id;
DROP TABLE task_inputs;
ALTER TABLE task_inputs_scoped RENAME TO task_inputs;
CREATE INDEX task_scoped_inputs ON task_inputs (task_id,generation,submission_id);

-- +goose StatementBegin
CREATE TRIGGER require_task_responsible_user_on_insert BEFORE INSERT ON tasks
WHEN NOT EXISTS (SELECT 1 FROM users WHERE id=NEW.user_id)
    OR (NEW.responsible_session_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM sessions WHERE id=NEW.responsible_session_id AND user_id=NEW.user_id
    ))
BEGIN
    SELECT RAISE(ABORT,'Task delivery requires its user');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER require_task_responsible_user_on_update BEFORE UPDATE OF user_id,responsible_session_id ON tasks
WHEN NEW.user_id<>OLD.user_id OR (NEW.responsible_session_id IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM sessions WHERE id=NEW.responsible_session_id AND user_id=NEW.user_id
))
BEGIN
    SELECT RAISE(ABORT,'Task delivery requires its original user');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER keep_task_session_links BEFORE UPDATE OF user_id,task_id,session_id ON task_sessions
WHEN NEW.user_id<>OLD.user_id OR NEW.task_id<>OLD.task_id OR NEW.session_id<>OLD.session_id
BEGIN
    SELECT RAISE(ABORT,'Task Session links cannot move');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER require_task_input_user BEFORE INSERT ON task_inputs
WHEN NOT EXISTS (
    SELECT 1 FROM submissions s JOIN sessions c ON c.id=s.session_id
    WHERE s.id=NEW.submission_id AND c.user_id=NEW.user_id
)
BEGIN
    SELECT RAISE(ABORT,'Task input requires its user');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER keep_task_input_links BEFORE UPDATE OF user_id,task_id,submission_id ON task_inputs
WHEN NEW.user_id<>OLD.user_id OR NEW.task_id<>OLD.task_id OR NEW.submission_id<>OLD.submission_id
BEGIN
    SELECT RAISE(ABORT,'Task input links cannot move');
END;
-- +goose StatementEnd

CREATE TEMP TABLE reject_ambiguous_operation_user (violation INTEGER CHECK (violation=0)) STRICT;
INSERT INTO reject_ambiguous_operation_user
SELECT 1 WHERE EXISTS (
    SELECT 1 FROM operations o LEFT JOIN users u ON u.id=o.user_id
    LEFT JOIN sessions c ON c.id=o.session_id
    WHERE u.id IS NULL OR c.user_id<>o.user_id
);
DROP TABLE reject_ambiguous_operation_user;

CREATE TABLE operations_by_user (
    key TEXT NOT NULL,
    bot_id TEXT NOT NULL,
    session_id INTEGER NOT NULL,
    source_request_id TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL,
    result TEXT NOT NULL,
    user_id TEXT NOT NULL REFERENCES users(id),
    PRIMARY KEY (user_id, key)
) STRICT;
INSERT INTO operations_by_user(key,bot_id,session_id,source_request_id,action,result,user_id)
SELECT key,bot_id,session_id,source_request_id,action,result,user_id FROM operations;
DROP TABLE operations;
ALTER TABLE operations_by_user RENAME TO operations;

CREATE INDEX operations_new_task_source ON operations (source_request_id) WHERE action = 'new';
CREATE INDEX task_creation_by_id ON operations (user_id, json_extract(result, '$.id'))
    WHERE action = 'new' AND json_valid(result);

-- +goose StatementBegin
CREATE TRIGGER require_operation_user BEFORE INSERT ON operations
WHEN NOT EXISTS (SELECT 1 FROM sessions WHERE id=NEW.session_id AND user_id=NEW.user_id)
BEGIN
    SELECT RAISE(ABORT,'Operation requires its Session user');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER keep_operation_user BEFORE UPDATE OF user_id,session_id ON operations
WHEN NEW.user_id<>OLD.user_id OR NEW.session_id<>OLD.session_id
BEGIN
    SELECT RAISE(ABORT,'Operation requires its original Session user');
END;
-- +goose StatementEnd

-- +goose Down
CREATE TEMP TABLE reject_user_operation_downgrade (blocked INTEGER CHECK (blocked=0)) STRICT;
INSERT INTO reject_user_operation_downgrade SELECT 1 FROM users WHERE id<>'owner';
DROP TABLE reject_user_operation_downgrade;

CREATE TABLE operations_before_scope (
    key TEXT PRIMARY KEY,
    bot_id TEXT NOT NULL,
    session_id INTEGER NOT NULL,
    source_request_id TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL,
    result TEXT NOT NULL,
    user_id TEXT NOT NULL DEFAULT 'owner'
) STRICT;
INSERT INTO operations_before_scope(key,bot_id,session_id,source_request_id,action,result,user_id)
SELECT key,bot_id,session_id,source_request_id,action,result,user_id FROM operations;
DROP TABLE operations;
ALTER TABLE operations_before_scope RENAME TO operations;

CREATE INDEX operations_new_task_source ON operations (source_request_id) WHERE action = 'new';
CREATE INDEX task_creation_by_id ON operations (json_extract(result, '$.id'))
    WHERE action = 'new' AND json_valid(result);

CREATE TEMP TABLE reject_task_user_downgrade (blocked INTEGER CHECK (blocked=0)) STRICT;
INSERT INTO reject_task_user_downgrade SELECT 1 FROM users WHERE id<>'owner';
DROP TABLE reject_task_user_downgrade;
DROP TRIGGER require_task_responsible_user_on_update;
DROP TRIGGER require_task_responsible_user_on_insert;

CREATE TABLE task_sessions_before_scope (
    task_id TEXT NOT NULL REFERENCES tasks(id),
    session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    linked_at INTEGER NOT NULL,
    PRIMARY KEY (task_id,session_id)
) STRICT;
INSERT INTO task_sessions_before_scope SELECT task_id,session_id,linked_at FROM task_sessions;
DROP TABLE task_sessions;
ALTER TABLE task_sessions_before_scope RENAME TO task_sessions;
CREATE INDEX task_sessions_session ON task_sessions (session_id);

CREATE TABLE task_inputs_before_scope (
    submission_id TEXT PRIMARY KEY REFERENCES submissions (id) ON DELETE CASCADE,
    task_id TEXT NOT NULL REFERENCES tasks(id),
    generation INTEGER NOT NULL DEFAULT 0
) STRICT;
INSERT INTO task_inputs_before_scope SELECT submission_id,task_id,generation FROM task_inputs;
DROP TABLE task_inputs;
ALTER TABLE task_inputs_before_scope RENAME TO task_inputs;
CREATE INDEX task_scoped_inputs ON task_inputs (task_id,generation,submission_id);

DROP INDEX session_user_identity;
DROP INDEX task_user_identity;

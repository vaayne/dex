-- +goose NO TRANSACTION
-- +goose Up
-- Disable cascades while a copy replaces the submissions table.
PRAGMA foreign_keys=OFF;
BEGIN IMMEDIATE;
CREATE TEMP TABLE reject_ambiguous_submission_user (violation INTEGER CHECK (violation=0)) STRICT;
INSERT INTO reject_ambiguous_submission_user
SELECT 1 WHERE EXISTS (
    SELECT 1 FROM submissions s LEFT JOIN sessions target ON target.id=s.session_id
    LEFT JOIN users u ON u.id=target.user_id
    LEFT JOIN submissions reply ON reply.id=s.parent_request_id
    LEFT JOIN sessions parent ON parent.id=reply.session_id
    LEFT JOIN sessions sender ON sender.id=s.session_sender_id
    LEFT JOIN sessions child ON child.id=s.result_child_id
    WHERE u.id IS NULL OR (s.parent_request_id IS NOT NULL AND
        (parent.id IS NULL OR parent.user_id<>target.user_id))
        OR (s.session_sender_id IS NOT NULL AND (sender.id IS NULL OR sender.user_id<>target.user_id))
        OR (s.result_child_id IS NOT NULL AND (child.id IS NULL OR child.user_id<>target.user_id))
);
CREATE TABLE submissions_scoped (
    id TEXT PRIMARY KEY,
    session_id INTEGER NOT NULL,
    content TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('pending', 'done', 'unanswered')),
    answer TEXT,
    reason TEXT,
    created_at INTEGER NOT NULL,
    settled_at INTEGER,
    source_key TEXT,
    attachments TEXT NOT NULL DEFAULT '[]',
    origin TEXT NOT NULL DEFAULT 'unknown',
    admitted_at INTEGER,
    when_busy TEXT NOT NULL DEFAULT 'followUp'
    CHECK (when_busy IN ('followUp', 'steer', 'reject')),
    parent_request_id TEXT REFERENCES submissions_scoped (id), result_child_id INTEGER REFERENCES sessions (id),
    native_answer_id INTEGER,
    channel_context TEXT NOT NULL DEFAULT '{}',
    channel_revoked INTEGER NOT NULL DEFAULT 0,
    required_reply_id TEXT NOT NULL DEFAULT '',
    stop_requested INTEGER NOT NULL DEFAULT 0 CHECK (stop_requested IN (0, 1)),
    exit_action TEXT NOT NULL DEFAULT ''
    CHECK (exit_action IN ('', 'notify_user', 'ask_user')),
    received_at INTEGER NOT NULL DEFAULT 0,
    reported_final INTEGER NOT NULL DEFAULT 0 CHECK (reported_final IN (0, 1)),
    source TEXT NOT NULL DEFAULT 'user'
    CHECK (source IN ('user', 'parent', 'child', 'automation', 'dream', 'wake', 'task', 'reset', 'event', 'event_report')),
    session_sender_id INTEGER REFERENCES sessions(id) ON DELETE SET NULL,
    user_id TEXT NOT NULL REFERENCES users(id),
    FOREIGN KEY (user_id,session_id) REFERENCES sessions (user_id,id)
) STRICT;
INSERT INTO submissions_scoped (rowid, id, session_id, content, status, answer, reason, created_at, settled_at, source_key, attachments, origin, admitted_at, when_busy, parent_request_id, result_child_id, native_answer_id, channel_context, channel_revoked, required_reply_id, stop_requested, exit_action, received_at, reported_final, source, session_sender_id, user_id)
SELECT s.rowid, s.id, s.session_id, s.content, s.status, s.answer, s.reason, s.created_at, s.settled_at, s.source_key, s.attachments, s.origin, s.admitted_at, s.when_busy, s.parent_request_id, s.result_child_id, s.native_answer_id, s.channel_context, s.channel_revoked, s.required_reply_id, s.stop_requested, s.exit_action, s.received_at, s.reported_final, s.source, s.session_sender_id, c.user_id FROM submissions s JOIN sessions c ON c.id=s.session_id;
DROP TRIGGER require_task_input_user;
DROP TABLE submissions;
ALTER TABLE submissions_scoped RENAME TO submissions;
-- +goose StatementBegin
CREATE TRIGGER check_docker_runner_submission
AFTER INSERT ON submissions
WHEN NEW.status = 'pending' AND EXISTS (
    SELECT 1 FROM sessions s JOIN bots b ON b.id = s.bot_id
    LEFT JOIN docker_runners d ON d.runner_id = coalesce(nullif(s.runner_id, ''), b.runner_id)
    WHERE s.id = NEW.session_id AND (
        d.phase <> 'ready'
        OR (d.runner_id IS NULL
            AND length(coalesce(nullif(s.runner_id, ''), b.runner_id)) = 39
            AND coalesce(nullif(s.runner_id, ''), b.runner_id) GLOB 'docker-*'
            AND substr(coalesce(nullif(s.runner_id, ''), b.runner_id), 8) NOT GLOB '*[^a-f0-9]*')
    )
)
BEGIN
    SELECT RAISE(ABORT, 'managed Docker Runner is unavailable');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER check_task_runner_submission
AFTER INSERT ON submissions
WHEN NEW.status = 'pending' AND EXISTS (
    SELECT 1 FROM sessions s JOIN bots b ON b.id = s.bot_id
    JOIN task_runner_leases l ON l.runner_id = coalesce(nullif(s.runner_id, ''), b.runner_id)
    WHERE s.id = NEW.session_id AND NOT EXISTS (
        SELECT 1 FROM tasks t JOIN task_runner_sessions g
            ON g.task_id = t.id AND g.generation = t.generation
        WHERE t.id = l.task_id AND t.generation = l.generation
          AND t.status IN ('in_progress', 'in_review') AND t.responsible_session_id IS NOT NULL
          AND g.session_id = s.id AND g.bot_id = s.bot_id AND s.runner_id = l.runner_id
          AND (t.assignee_bot_id = s.bot_id OR EXISTS (
              SELECT 1 FROM task_runner_collaborators c WHERE c.task_id = t.id AND c.bot_id = s.bot_id
          ))
    )
)
BEGIN
    SELECT RAISE(ABORT, 'Task Runner Session is not authorized');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER require_task_input_user BEFORE INSERT ON task_inputs
WHEN NOT EXISTS (
    SELECT 1 FROM submissions
    WHERE id=NEW.submission_id AND user_id=NEW.user_id
)
BEGIN
    SELECT RAISE(ABORT,'Task input requires its user');
END;
-- +goose StatementEnd
CREATE INDEX submissions_channel_ingress ON submissions (received_at)
    WHERE source = 'user' AND origin LIKE '%:%';
CREATE INDEX submissions_channel_pending ON submissions (origin, session_id)
WHERE status = 'pending';
CREATE UNIQUE INDEX submissions_child_answer ON submissions (result_child_id, native_answer_id);
CREATE UNIQUE INDEX submissions_one_unadmitted_task_wake ON submissions (session_id)
    WHERE source = 'task' AND status = 'pending' AND admitted_at IS NULL;
CREATE INDEX submissions_pending ON submissions (created_at) WHERE status = 'pending';
CREATE INDEX submissions_pending_session ON submissions (session_id, admitted_at) WHERE status = 'pending';
CREATE INDEX submissions_session_created ON submissions (session_id, created_at);
CREATE INDEX submissions_session_settled ON submissions (session_id, settled_at)
WHERE status <> 'pending';
CREATE INDEX submissions_session_source ON submissions (session_id, source);
CREATE UNIQUE INDEX submissions_source_key ON submissions (user_id,source_key);
CREATE INDEX submissions_user_status_created ON submissions (user_id,status,created_at);

-- +goose StatementBegin
CREATE TRIGGER require_submission_relations_user BEFORE INSERT ON submissions
WHEN (NEW.parent_request_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM submissions WHERE id=NEW.parent_request_id AND user_id=NEW.user_id
    )) OR (NEW.session_sender_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM sessions WHERE id=NEW.session_sender_id AND user_id=NEW.user_id
    )) OR (NEW.result_child_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM sessions WHERE id=NEW.result_child_id AND user_id=NEW.user_id
    ))
BEGIN
    SELECT RAISE(ABORT,'Submission relations require its user');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER keep_submission_relations_user BEFORE UPDATE OF user_id,session_id,parent_request_id,session_sender_id,result_child_id ON submissions
WHEN NEW.user_id<>OLD.user_id
    OR (NEW.parent_request_id IS NOT OLD.parent_request_id AND NEW.parent_request_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM submissions WHERE id=NEW.parent_request_id AND user_id=NEW.user_id
    )) OR (NEW.session_sender_id IS NOT OLD.session_sender_id AND NEW.session_sender_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM sessions WHERE id=NEW.session_sender_id AND user_id=NEW.user_id
    )) OR (NEW.result_child_id IS NOT OLD.result_child_id AND NEW.result_child_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM sessions WHERE id=NEW.result_child_id AND user_id=NEW.user_id
    ))
BEGIN
    SELECT RAISE(ABORT,'Submission relations require its original user');
END;
-- +goose StatementEnd

INSERT INTO reject_ambiguous_submission_user SELECT count(*) FROM pragma_foreign_key_check;
DROP TABLE reject_ambiguous_submission_user;
COMMIT;
PRAGMA foreign_keys=ON;

-- +goose Down
PRAGMA foreign_keys=OFF;
BEGIN IMMEDIATE;
CREATE TEMP TABLE reject_submission_user_downgrade (blocked INTEGER CHECK (blocked=0)) STRICT;
INSERT INTO reject_submission_user_downgrade SELECT 1 FROM users WHERE id<>'owner';
CREATE TABLE submissions_before_scope (
    id TEXT PRIMARY KEY,
    session_id INTEGER NOT NULL REFERENCES "sessions" (id),
    content TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('pending', 'done', 'unanswered')),
    answer TEXT,
    reason TEXT,
    created_at INTEGER NOT NULL,
    settled_at INTEGER,
    source_key TEXT,
    attachments TEXT NOT NULL DEFAULT '[]',
    origin TEXT NOT NULL DEFAULT 'unknown',
    admitted_at INTEGER,
    when_busy TEXT NOT NULL DEFAULT 'followUp'
    CHECK (when_busy IN ('followUp', 'steer', 'reject')),
    parent_request_id TEXT REFERENCES submissions_before_scope (id), result_child_id INTEGER REFERENCES sessions (id),
    native_answer_id INTEGER,
    channel_context TEXT NOT NULL DEFAULT '{}',
    channel_revoked INTEGER NOT NULL DEFAULT 0,
    required_reply_id TEXT NOT NULL DEFAULT '',
    stop_requested INTEGER NOT NULL DEFAULT 0 CHECK (stop_requested IN (0, 1)),
    exit_action TEXT NOT NULL DEFAULT ''
    CHECK (exit_action IN ('', 'notify_user', 'ask_user')),
    received_at INTEGER NOT NULL DEFAULT 0,
    reported_final INTEGER NOT NULL DEFAULT 0 CHECK (reported_final IN (0, 1)),
    source TEXT NOT NULL DEFAULT 'user'
    CHECK (source IN ('user', 'parent', 'child', 'automation', 'dream', 'wake', 'task', 'reset', 'event', 'event_report')),
    session_sender_id INTEGER REFERENCES sessions(id) ON DELETE SET NULL) STRICT;
INSERT INTO submissions_before_scope (rowid, id, session_id, content, status, answer, reason, created_at, settled_at, source_key, attachments, origin, admitted_at, when_busy, parent_request_id, result_child_id, native_answer_id, channel_context, channel_revoked, required_reply_id, stop_requested, exit_action, received_at, reported_final, source, session_sender_id)
SELECT rowid, id, session_id, content, status, answer, reason, created_at, settled_at, source_key, attachments, origin, admitted_at, when_busy, parent_request_id, result_child_id, native_answer_id, channel_context, channel_revoked, required_reply_id, stop_requested, exit_action, received_at, reported_final, source, session_sender_id FROM submissions;
DROP TRIGGER require_task_input_user;
DROP TABLE submissions;
ALTER TABLE submissions_before_scope RENAME TO submissions;
-- +goose StatementBegin
CREATE TRIGGER check_docker_runner_submission
AFTER INSERT ON submissions
WHEN NEW.status = 'pending' AND EXISTS (
    SELECT 1 FROM sessions s JOIN bots b ON b.id = s.bot_id
    LEFT JOIN docker_runners d ON d.runner_id = coalesce(nullif(s.runner_id, ''), b.runner_id)
    WHERE s.id = NEW.session_id AND (
        d.phase <> 'ready'
        OR (d.runner_id IS NULL
            AND length(coalesce(nullif(s.runner_id, ''), b.runner_id)) = 39
            AND coalesce(nullif(s.runner_id, ''), b.runner_id) GLOB 'docker-*'
            AND substr(coalesce(nullif(s.runner_id, ''), b.runner_id), 8) NOT GLOB '*[^a-f0-9]*')
    )
)
BEGIN
    SELECT RAISE(ABORT, 'managed Docker Runner is unavailable');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER check_task_runner_submission
AFTER INSERT ON submissions
WHEN NEW.status = 'pending' AND EXISTS (
    SELECT 1 FROM sessions s JOIN bots b ON b.id = s.bot_id
    JOIN task_runner_leases l ON l.runner_id = coalesce(nullif(s.runner_id, ''), b.runner_id)
    WHERE s.id = NEW.session_id AND NOT EXISTS (
        SELECT 1 FROM tasks t JOIN task_runner_sessions g
            ON g.task_id = t.id AND g.generation = t.generation
        WHERE t.id = l.task_id AND t.generation = l.generation
          AND t.status IN ('in_progress', 'in_review') AND t.responsible_session_id IS NOT NULL
          AND g.session_id = s.id AND g.bot_id = s.bot_id AND s.runner_id = l.runner_id
          AND (t.assignee_bot_id = s.bot_id OR EXISTS (
              SELECT 1 FROM task_runner_collaborators c WHERE c.task_id = t.id AND c.bot_id = s.bot_id
          ))
    )
)
BEGIN
    SELECT RAISE(ABORT, 'Task Runner Session is not authorized');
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
CREATE INDEX submissions_channel_ingress ON submissions (received_at)
    WHERE source = 'user' AND origin LIKE '%:%';
CREATE INDEX submissions_channel_pending ON submissions (origin, session_id)
WHERE status = 'pending';
CREATE UNIQUE INDEX submissions_child_answer ON submissions (result_child_id, native_answer_id);
CREATE UNIQUE INDEX submissions_one_unadmitted_task_wake ON submissions (session_id)
    WHERE source = 'task' AND status = 'pending' AND admitted_at IS NULL;
CREATE INDEX submissions_pending ON submissions (created_at) WHERE status = 'pending';
CREATE INDEX submissions_pending_session ON submissions (session_id, admitted_at) WHERE status = 'pending';
CREATE INDEX submissions_session_created ON submissions (session_id, created_at);
CREATE INDEX submissions_session_settled ON submissions (session_id, settled_at)
WHERE status <> 'pending';
CREATE INDEX submissions_session_source ON submissions (session_id, source);
CREATE UNIQUE INDEX submissions_source_key ON submissions (source_key);
INSERT INTO reject_submission_user_downgrade SELECT count(*) FROM pragma_foreign_key_check;
DROP TABLE reject_submission_user_downgrade;
COMMIT;
PRAGMA foreign_keys=ON;

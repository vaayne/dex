-- +goose Up
-- Dex owns the schema. Keep the version in sync with harness durable storage.
DROP INDEX sessions_native;
CREATE UNIQUE INDEX sessions_native ON sessions(execution_id) WHERE execution_id IS NOT NULL;
CREATE TABLE durable_schema (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    version INTEGER NOT NULL CHECK (version >= 0)
) STRICT;
CREATE TABLE durable_metadata (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    next_id TEXT NOT NULL,
    next_seq INTEGER NOT NULL
) STRICT;
CREATE TABLE exec_record_ids (
    id INTEGER PRIMARY KEY,
    bot_id TEXT NOT NULL,
    record_type TEXT NOT NULL CHECK (record_type IN ('conversation', 'entry', 'task', 'submission', 'document'))
) STRICT;
CREATE TABLE exec_conversations (
    id INTEGER PRIMARY KEY REFERENCES exec_record_ids(id) ON DELETE CASCADE,
    owner_conversation_id INTEGER,
    owner_task_id INTEGER,
    record TEXT NOT NULL CHECK (json_valid(record))
) STRICT;
CREATE INDEX exec_conversations_by_owner_conversation ON exec_conversations (owner_conversation_id, id);
CREATE INDEX exec_conversations_by_owner_task ON exec_conversations (owner_task_id, id);
CREATE TABLE exec_entries (
    id INTEGER PRIMARY KEY REFERENCES exec_record_ids(id) ON DELETE CASCADE,
    conversation_id INTEGER NOT NULL,
    head INTEGER,
    commit_seq INTEGER NOT NULL,
    record TEXT NOT NULL CHECK (json_valid(record))
) STRICT;
CREATE INDEX exec_entries_by_conversation ON exec_entries (conversation_id, id DESC);
CREATE INDEX exec_entry_heads_by_conversation ON exec_entries (conversation_id, id DESC) WHERE head IS NOT NULL;
CREATE TABLE exec_submissions (
    id INTEGER PRIMARY KEY REFERENCES exec_record_ids(id) ON DELETE CASCADE,
    conversation_id INTEGER NOT NULL,
    request_id TEXT,
    status TEXT NOT NULL CHECK (status IN ('queued', 'placed', 'done', 'unanswered')),
    record TEXT NOT NULL CHECK (json_valid(record))
) STRICT;
CREATE INDEX exec_submissions_by_request ON exec_submissions (conversation_id, request_id);
CREATE INDEX exec_submissions_by_conversation ON exec_submissions (conversation_id, id);
CREATE INDEX exec_submissions_by_status ON exec_submissions (status, id);
CREATE TABLE exec_documents (
    id INTEGER PRIMARY KEY REFERENCES exec_record_ids(id) ON DELETE CASCADE,
    kind TEXT NOT NULL,
    family INTEGER NOT NULL CHECK (family IN (0, 1)),
    key_value TEXT NOT NULL,
    scope_kind TEXT NOT NULL CHECK (scope_kind IN ('session', 'conversation', 'task')),
    owner_id INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    retired_at INTEGER,
    record TEXT NOT NULL CHECK (json_valid(record))
) STRICT;
CREATE INDEX exec_documents_by_address
    ON exec_documents (kind, scope_kind, owner_id, family, key_value, created_at DESC, retired_at);
CREATE INDEX exec_documents_by_scope ON exec_documents (scope_kind, owner_id, id);
CREATE INDEX exec_documents_by_scope_kind ON exec_documents (scope_kind, owner_id, kind, id);
CREATE TABLE exec_document_revisions (
    document_id INTEGER NOT NULL REFERENCES exec_documents(id) ON DELETE CASCADE,
    seq INTEGER NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('base', 'delta')),
    version INTEGER NOT NULL,
    content TEXT NOT NULL CHECK (json_valid(content)),
    PRIMARY KEY (document_id, seq)
) STRICT;
CREATE INDEX exec_document_revisions_by_kind ON exec_document_revisions (document_id, kind, seq DESC);
CREATE TABLE exec_tasks (
    id INTEGER PRIMARY KEY REFERENCES exec_record_ids(id) ON DELETE CASCADE,
    conversation_id INTEGER NOT NULL,
    kind TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('pending', 'running', 'waiting', 'sleeping', 'completing', 'terminal')),
    abort_requested INTEGER NOT NULL CHECK (abort_requested IN (0, 1)),
    background INTEGER NOT NULL CHECK (background IN (0, 1)),
    record TEXT NOT NULL CHECK (json_valid(record))
) STRICT;
CREATE INDEX exec_tasks_by_status ON exec_tasks (status, id);
CREATE INDEX exec_tasks_by_conversation ON exec_tasks (conversation_id, id);
CREATE INDEX exec_tasks_by_kind ON exec_tasks (kind, id);
CREATE INDEX exec_tasks_by_abort_requested ON exec_tasks (abort_requested, id);
CREATE INDEX exec_tasks_by_background ON exec_tasks (background, id);

INSERT INTO durable_schema VALUES (1, 4);
INSERT INTO durable_metadata VALUES (1, '2', 1);

CREATE INDEX exec_record_ids_bot ON exec_record_ids(bot_id, id);

-- +goose StatementBegin
CREATE TRIGGER delete_bot_execution AFTER DELETE ON bots BEGIN
    DELETE FROM exec_record_ids WHERE bot_id = OLD.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER delete_bot_execution;
DROP INDEX sessions_native;
CREATE UNIQUE INDEX sessions_native ON sessions(bot_id, execution_id) WHERE execution_id IS NOT NULL;
DROP TABLE exec_document_revisions;
DROP TABLE exec_conversations;
DROP TABLE exec_entries;
DROP TABLE exec_tasks;
DROP TABLE exec_submissions;
DROP TABLE exec_documents;
DROP TABLE exec_record_ids;
DROP TABLE durable_schema;
DROP TABLE durable_metadata;

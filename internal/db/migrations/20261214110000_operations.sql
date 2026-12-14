-- +goose Up
-- One receipt table for idempotent tool calls and Session operations. A Web
-- operation such as a fork or a compaction has no source input.
CREATE TABLE operations (
    key TEXT PRIMARY KEY,
    bot_id TEXT NOT NULL,
    session_id INTEGER NOT NULL,
    source_request_id TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL,
    result TEXT NOT NULL
) STRICT;

INSERT INTO operations (key, bot_id, session_id, source_request_id, action, result)
SELECT key, bot_id, session_id, source_request_id, action, result FROM task_tool_operations;
INSERT OR IGNORE INTO operations (key, bot_id, session_id, source_request_id, action, result)
SELECT key, bot_id, session_id, source_request_id, action, result FROM automation_tool_operations;
INSERT OR IGNORE INTO operations (key, bot_id, session_id, action, result)
SELECT f.id, c.bot_id, f.source_id, 'fork', json_object('entryId', f.entry_id,
    'before', json(CASE WHEN f.before_entry = 1 THEN 'true' ELSE 'false' END), 'forkId', f.fork_id)
FROM fork_receipts f JOIN sessions c ON c.id = f.source_id;
INSERT OR IGNORE INTO operations (key, bot_id, session_id, action, result)
SELECT r.id, c.bot_id, r.session_id, 'compact', json_object('instructions', r.instructions)
FROM compact_receipts r JOIN sessions c ON c.id = r.session_id;

DROP TABLE task_tool_operations;
DROP TABLE automation_tool_operations;
DROP TABLE fork_receipts;
DROP TABLE compact_receipts;

CREATE INDEX operations_new_task_source ON operations (source_request_id) WHERE action = 'new';
CREATE INDEX task_creation_by_id ON operations (json_extract(result, '$.id'))
    WHERE action = 'new' AND json_valid(result);

-- +goose Down
CREATE TABLE task_tool_operations (
  key TEXT PRIMARY KEY,
  bot_id TEXT NOT NULL,
  session_id INTEGER NOT NULL,
  source_request_id TEXT NOT NULL,
  action TEXT NOT NULL,
  result TEXT NOT NULL
) STRICT;
CREATE INDEX task_tool_operations_new_source ON task_tool_operations (source_request_id)
WHERE action = 'new';
CREATE TABLE automation_tool_operations (
    key TEXT PRIMARY KEY,
    bot_id TEXT NOT NULL REFERENCES bots(id),
    session_id INTEGER NOT NULL REFERENCES sessions(id),
    source_request_id TEXT NOT NULL REFERENCES submissions(id),
    action TEXT NOT NULL,
    result TEXT NOT NULL
) STRICT;
CREATE TABLE fork_receipts (
    id TEXT PRIMARY KEY,
    source_id INTEGER NOT NULL REFERENCES sessions(id),
    entry_id INTEGER NOT NULL,
    before_entry INTEGER NOT NULL,
    fork_id INTEGER NOT NULL REFERENCES sessions(id)
) STRICT;
CREATE TABLE compact_receipts (
    id TEXT PRIMARY KEY,
    session_id INTEGER NOT NULL REFERENCES sessions(id),
    instructions TEXT NOT NULL
) STRICT;
-- Only update is an action of both tools. An Automation result has a schedule.
INSERT INTO automation_tool_operations (key, bot_id, session_id, source_request_id, action, result)
SELECT key, bot_id, session_id, source_request_id, action, result FROM operations
WHERE source_request_id <> '' AND (action IN ('create', 'run')
    OR action = 'update' AND json_valid(result) AND result ->> '$.schedule' IS NOT NULL);
INSERT INTO task_tool_operations (key, bot_id, session_id, source_request_id, action, result)
SELECT key, bot_id, session_id, source_request_id, action, result FROM operations
WHERE action NOT IN ('fork', 'compact') AND source_request_id <> ''
    AND key NOT IN (SELECT key FROM automation_tool_operations);
INSERT INTO fork_receipts (id, source_id, entry_id, before_entry, fork_id)
SELECT key, session_id, result ->> '$.entryId', CASE WHEN result ->> '$.before' THEN 1 ELSE 0 END, result ->> '$.forkId'
FROM operations WHERE action = 'fork';
INSERT INTO compact_receipts (id, session_id, instructions)
SELECT key, session_id, result ->> '$.instructions' FROM operations WHERE action = 'compact';
DROP TABLE operations;
CREATE INDEX task_creation_by_id ON task_tool_operations(json_extract(result, '$.id'))
    WHERE action = 'new' AND json_valid(result);

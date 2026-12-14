-- +goose Up
-- 1. A Task question stays in its own delivery Session, so Main no longer queues one.
-- Dismiss saved queued questions before the one-open index covers them.
UPDATE questions
SET status = 'dismissed', settled_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE queued = 1 AND status IN ('open', 'answered');
DROP INDEX questions_one_open;
ALTER TABLE questions DROP COLUMN queued;
CREATE UNIQUE INDEX questions_one_open ON questions (session_id) WHERE status = 'open';

-- 2. Dex queues an attachment only with its notification. A file snapshot without one
-- can never be sent, so remove it and the trigger that released it.
DELETE FROM outbox_files WHERE outbox_id IS NULL;
DROP TRIGGER release_unanswered_outbox_files;

-- 3. One receipt table for idempotent tool calls and Session operations. A Web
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

-- 4. One field names who produced a Session input. Origin keeps only the reply
-- route: web, a channel peer, or empty for an input without a route.
-- SQLite tests the CHECK against existing rows, so the default must pass it.
-- Every insert names the source; the default only serves the backfill.
ALTER TABLE submissions ADD COLUMN source TEXT NOT NULL DEFAULT 'user'
  CHECK (source IN ('user', 'parent', 'child', 'automation', 'dream', 'wake', 'task', 'reset'));

UPDATE submissions SET source = CASE
  WHEN kind = 'task_wake' THEN 'task'
  WHEN kind = 'wake' THEN 'wake'
  WHEN kind = 'session_result' AND producer = 'sub_session' THEN 'child'
  -- Legacy Task alerts were plugin results; they belong to the Task.
  WHEN kind = 'session_result' THEN 'task'
  WHEN kind = 'context_reset' THEN 'reset'
  WHEN producer = 'sub_session' THEN 'parent'
  WHEN producer = 'scheduler' AND origin = 'dream' THEN 'dream'
  WHEN producer = 'scheduler' THEN 'automation'
  ELSE 'user'
END;

-- A Task wake freezes its content when native admission starts. A stored
-- snapshot is that frozen content; later pointers wait for the next wake.
UPDATE submissions SET
  content = (SELECT t.content FROM task_wake_admission_snapshots t WHERE t.submission_id = submissions.id),
  admitted_at = coalesce(admitted_at, unixepoch() * 1000)
WHERE id IN (SELECT submission_id FROM task_wake_admission_snapshots);

DROP TRIGGER release_task_wake_admission_snapshot;
DROP TABLE task_wake_admission_snapshots;

-- Only Web and channel peers are routes. Task, automation, dream, and legacy
-- unknown origins named a producer. Delegated, scheduled, and Task inputs
-- have no reply route.
UPDATE submissions SET origin = ''
WHERE origin IN ('task', 'automation', 'dream', 'unknown')
   OR source IN ('parent', 'child', 'automation', 'dream', 'task');

DROP INDEX submissions_one_unadmitted_task_wake;
DROP INDEX submissions_session_kind;
DROP INDEX submissions_channel_ingress;
ALTER TABLE submissions DROP COLUMN kind;
ALTER TABLE submissions DROP COLUMN producer;
ALTER TABLE submissions DROP COLUMN reply_channel;
ALTER TABLE submissions DROP COLUMN reply_peer;

CREATE UNIQUE INDEX submissions_one_unadmitted_task_wake ON submissions (session_id)
WHERE source = 'task' AND status = 'pending' AND admitted_at IS NULL;
CREATE INDEX submissions_session_source ON submissions (session_id, source);
CREATE INDEX submissions_channel_ingress ON submissions (received_at)
WHERE source = 'user' AND origin LIKE '%:%';

-- 5. tasks.responsible_session_id is the only binding of a Task to its delivery.
-- A Session belongs to a delivery through that column and its parent_id
-- chain, so the copied scope columns on sessions go. task_sessions keeps only
-- the history of linked Sessions; the primary flag and the projected turn
-- state go, and readers derive the state from the latest parent turn.
DROP INDEX task_scoped_sessions;
ALTER TABLE sessions DROP COLUMN scope_generation;
ALTER TABLE sessions DROP COLUMN scope_task_id;

CREATE TABLE task_sessions_new (
  task_id TEXT NOT NULL REFERENCES tasks(id),
  session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  linked_at INTEGER NOT NULL,
  PRIMARY KEY (task_id, session_id)
) STRICT;
INSERT INTO task_sessions_new (task_id, session_id, linked_at)
SELECT task_id, session_id, min(started_at) FROM task_sessions GROUP BY task_id, session_id;
DROP TABLE task_sessions;
ALTER TABLE task_sessions_new RENAME TO task_sessions;
CREATE INDEX task_sessions_session ON task_sessions (session_id);

-- 6. A Session has no identity of its own. parent_id makes a child and
-- forked_from a fork. A Dream owns the Session of its dream submission.
-- An Automation owns the Session in automation_runs.session_id; a reused
-- Session has one row for each run. channel_key names only the communication
-- entry: Main or a chat.
ALTER TABLE automation_runs ADD COLUMN session_id INTEGER REFERENCES sessions(id) ON DELETE SET NULL;
UPDATE automation_runs SET session_id = (
  SELECT c.id FROM submissions s JOIN sessions c ON c.id = s.session_id
  WHERE s.id = automation_runs.id AND c.channel_key LIKE 'automation:%'
);
CREATE INDEX automation_runs_session ON automation_runs (session_id) WHERE session_id IS NOT NULL;

UPDATE sessions SET channel_key = 'chat:' || lower(hex(randomblob(16)))
WHERE channel_key LIKE 'automation:%' OR channel_key LIKE 'dream:%';

ALTER TABLE sessions DROP COLUMN is_child;

-- 7. Web notifications are Outbox messages on the web channel, already delivered
-- to the timeline. Channel notification targets come directly from
-- configured_channel_addresses instead of a shadow table.
INSERT INTO outbox_messages (
    id, event_id, bot_id, session_id, source_submission_id,
    kind, peer, body, status, created_at, delivered_at
)
SELECT
    CASE WHEN EXISTS (SELECT 1 FROM outbox_messages o WHERE o.id = n.id) THEN 'web:' || n.id ELSE n.id END,
    n.event_id, n.bot_id, n.session_id, n.source_submission_id,
    'proactive', 'web:timeline', n.body, 'sent', n.created_at, n.created_at
FROM web_notifications n
ORDER BY n.rowid;

DROP TABLE web_notifications;
CREATE INDEX outbox_messages_web_session ON outbox_messages (session_id) WHERE channel = 'web';

DROP TRIGGER cancel_unpaired_channel_work;
DROP TRIGGER clear_revoked_automation_target;
DROP TRIGGER automation_notification_target_update;
DROP TRIGGER automation_notification_target_insert;
DROP TRIGGER bot_notification_target_update;
DROP TRIGGER automation_notification_target_identity;
DROP VIEW cancel_unpaired_channel_work;
DROP VIEW configured_channel_addresses;

CREATE VIEW configured_channel_addresses AS
SELECT s.bot_id, 'telegram' AS platform, substr(s.token, 1, instr(s.token, ':') - 1) AS account_id,
       'telegram:' || CAST(u.value AS INTEGER) AS peer,
       substr(s.token, 1, instr(s.token, ':') - 1) || '/telegram:' || CAST(u.value AS INTEGER) AS id
FROM telegram_settings s, json_each('[' || replace(json_quote(replace(s.allowed_users, ' ', '')), ',', '","') || ']') u
WHERE CAST(u.value AS INTEGER) > 0 AND CAST(CAST(u.value AS INTEGER) AS TEXT) = u.value
UNION ALL
SELECT bot_id, 'feishu', app_id, 'feishu:' || owner_id, app_id || '/feishu:' || owner_id
FROM feishu_settings WHERE owner_id <> ''
UNION ALL
SELECT bot_id, 'wechat', wechat_bot_id, 'wechat:' || owner, wechat_bot_id || '/wechat:' || owner
FROM wechat_settings WHERE owner <> '';

CREATE VIEW cancel_unpaired_channel_work AS SELECT bot_id, platform FROM configured_channel_addresses WHERE 0;

ALTER TABLE bots ADD COLUMN primary_notification_target TEXT;
UPDATE bots SET primary_notification_target = (
    SELECT a.id FROM automation_notification_targets t
    JOIN configured_channel_addresses a
      ON a.bot_id = t.bot_id AND a.platform = t.platform AND a.account_id = t.account_id AND a.peer = t.peer
    WHERE t.id = bots.primary_notification_target_id AND t.bot_id = bots.id
) WHERE primary_notification_target_id IS NOT NULL;
ALTER TABLE bots DROP COLUMN primary_notification_target_id;

ALTER TABLE automations ADD COLUMN notification_target TEXT;
UPDATE automations SET notification_target = (
    SELECT a.id FROM automation_notification_targets t
    JOIN configured_channel_addresses a
      ON a.bot_id = t.bot_id AND a.platform = t.platform AND a.account_id = t.account_id AND a.peer = t.peer
    WHERE t.id = automations.notification_target_id AND t.bot_id = automations.bot_id
) WHERE notification_target_id IS NOT NULL;
UPDATE automations SET notification_route = 'none'
WHERE notification_route = 'target' AND notification_target IS NULL;
ALTER TABLE automations DROP COLUMN notification_target_id;

DROP TABLE automation_notification_targets;

-- +goose StatementBegin
CREATE TRIGGER bot_notification_target_update BEFORE UPDATE OF primary_notification_target ON bots
WHEN NEW.primary_notification_target IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM configured_channel_addresses a WHERE a.bot_id = NEW.id AND a.id = NEW.primary_notification_target
)
BEGIN SELECT RAISE(ABORT, 'notification target is not paired for this bot'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER automation_notification_target_insert BEFORE INSERT ON automations
WHEN NEW.notification_target IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM configured_channel_addresses a WHERE a.bot_id = NEW.bot_id AND a.id = NEW.notification_target
)
BEGIN SELECT RAISE(ABORT, 'notification target is not paired for this bot'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER automation_notification_target_update BEFORE UPDATE OF notification_target, bot_id ON automations
WHEN NEW.notification_target IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM configured_channel_addresses a WHERE a.bot_id = NEW.bot_id AND a.id = NEW.notification_target
)
BEGIN SELECT RAISE(ABORT, 'notification target is not paired for this bot'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER cancel_unpaired_channel_work INSTEAD OF INSERT ON cancel_unpaired_channel_work
BEGIN
    UPDATE outbox_messages SET status = 'failed', error = 'channel is not paired', retry_at = 0
    WHERE bot_id = NEW.bot_id AND channel = NEW.platform AND status = 'pending' AND NOT EXISTS (
        SELECT 1 FROM configured_channel_addresses a
        WHERE a.bot_id = NEW.bot_id AND a.platform = NEW.platform
          AND a.account_id = outbox_messages.channel_context ->> 'accountId'
          AND a.peer = CASE WHEN NEW.platform = 'telegram'
              THEN coalesce('telegram:' || nullif(outbox_messages.channel_context ->> 'senderId', ''), outbox_messages.peer)
              ELSE outbox_messages.peer END
    );
    UPDATE channel_commands SET delivered_at = unixepoch() * 1000, answer = ''
    WHERE bot_id = NEW.bot_id AND peer LIKE NEW.platform || ':%' AND delivered_at IS NULL AND NOT EXISTS (
        SELECT 1 FROM configured_channel_addresses a
        WHERE a.bot_id = NEW.bot_id AND a.platform = NEW.platform
          AND a.account_id = channel_commands.channel_context ->> 'accountId'
          AND a.peer = CASE WHEN NEW.platform = 'telegram'
              THEN coalesce('telegram:' || nullif(channel_commands.channel_context ->> 'senderId', ''), channel_commands.peer)
              ELSE channel_commands.peer END
    );
    DELETE FROM telegram_callbacks
    WHERE NEW.platform = 'telegram' AND bot_id = NEW.bot_id AND consumed_at IS NULL AND NOT EXISTS (
        SELECT 1 FROM configured_channel_addresses a
        WHERE a.bot_id = NEW.bot_id AND a.platform = 'telegram'
          AND a.account_id = telegram_callbacks.channel_context ->> 'accountId'
          AND a.peer = 'telegram:' || (telegram_callbacks.channel_context ->> 'senderId')
    );
    UPDATE automations SET notification_route = 'none', notification_target = NULL
    WHERE bot_id = NEW.bot_id AND notification_target IS NOT NULL
      AND notification_target LIKE '%/' || NEW.platform || ':%'
      AND NOT EXISTS (
          SELECT 1 FROM configured_channel_addresses a
          WHERE a.bot_id = NEW.bot_id AND a.id = automations.notification_target
      );
    UPDATE bots SET primary_notification_target = NULL
    WHERE id = NEW.bot_id AND primary_notification_target IS NOT NULL
      AND primary_notification_target LIKE '%/' || NEW.platform || ':%'
      AND NOT EXISTS (
          SELECT 1 FROM configured_channel_addresses a
          WHERE a.bot_id = NEW.bot_id AND a.id = bots.primary_notification_target
      );
END;
-- +goose StatementEnd

-- +goose Down
-- 7. Restore web_notifications and automation_notification_targets.
DROP TRIGGER cancel_unpaired_channel_work;
DROP TRIGGER automation_notification_target_update;
DROP TRIGGER automation_notification_target_insert;
DROP TRIGGER bot_notification_target_update;
DROP VIEW cancel_unpaired_channel_work;
DROP VIEW configured_channel_addresses;

CREATE TABLE automation_notification_targets (
    id TEXT PRIMARY KEY,
    bot_id TEXT NOT NULL REFERENCES bots(id),
    platform TEXT NOT NULL CHECK (platform IN ('telegram', 'feishu', 'wechat')),
    account_id TEXT NOT NULL,
    peer TEXT NOT NULL,
    UNIQUE (bot_id, platform, account_id, peer)
) STRICT;

CREATE VIEW configured_channel_addresses AS
SELECT s.bot_id, 'telegram' AS platform, substr(s.token, 1, instr(s.token, ':') - 1) AS account_id,
       'telegram:' || CAST(u.value AS INTEGER) AS peer
FROM telegram_settings s, json_each('[' || replace(json_quote(replace(s.allowed_users, ' ', '')), ',', '","') || ']') u
WHERE CAST(u.value AS INTEGER) > 0 AND CAST(CAST(u.value AS INTEGER) AS TEXT) = u.value
UNION ALL
SELECT bot_id, 'feishu', app_id, 'feishu:' || owner_id FROM feishu_settings WHERE owner_id <> ''
UNION ALL
SELECT bot_id, 'wechat', wechat_bot_id, 'wechat:' || owner FROM wechat_settings WHERE owner <> '';

CREATE VIEW cancel_unpaired_channel_work AS SELECT bot_id, platform FROM configured_channel_addresses WHERE 0;

INSERT INTO automation_notification_targets (id, bot_id, platform, account_id, peer)
SELECT bot_id || '/' || account_id || '/' || peer, bot_id, platform, account_id, peer
FROM configured_channel_addresses;

ALTER TABLE bots ADD COLUMN primary_notification_target_id TEXT REFERENCES automation_notification_targets(id) ON DELETE SET NULL;
UPDATE bots SET primary_notification_target_id = (
    SELECT t.id FROM automation_notification_targets t
    WHERE t.bot_id = bots.id AND (t.account_id || '/' || t.peer) = bots.primary_notification_target
) WHERE primary_notification_target IS NOT NULL;
ALTER TABLE bots DROP COLUMN primary_notification_target;

ALTER TABLE automations ADD COLUMN notification_target_id TEXT REFERENCES automation_notification_targets(id) ON DELETE SET NULL;
UPDATE automations SET notification_target_id = (
    SELECT t.id FROM automation_notification_targets t
    WHERE t.bot_id = automations.bot_id AND (t.account_id || '/' || t.peer) = automations.notification_target
) WHERE notification_target IS NOT NULL;
ALTER TABLE automations DROP COLUMN notification_target;

-- +goose StatementBegin
CREATE TRIGGER automation_notification_target_identity BEFORE UPDATE ON automation_notification_targets
BEGIN SELECT RAISE(ABORT, 'notification target identity is immutable'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER bot_notification_target_update BEFORE UPDATE OF primary_notification_target_id ON bots
WHEN NEW.primary_notification_target_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM automation_notification_targets t WHERE t.id = NEW.primary_notification_target_id AND t.bot_id = NEW.id)
BEGIN SELECT RAISE(ABORT, 'notification target belongs to another agent'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER automation_notification_target_insert BEFORE INSERT ON automations
WHEN NEW.notification_target_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM automation_notification_targets t WHERE t.id = NEW.notification_target_id AND t.bot_id = NEW.bot_id)
BEGIN SELECT RAISE(ABORT, 'notification target belongs to another agent'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER automation_notification_target_update BEFORE UPDATE OF notification_target_id, bot_id ON automations
WHEN NEW.notification_target_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM automation_notification_targets t WHERE t.id = NEW.notification_target_id AND t.bot_id = NEW.bot_id)
BEGIN SELECT RAISE(ABORT, 'notification target belongs to another agent'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER clear_revoked_automation_target BEFORE DELETE ON automation_notification_targets
BEGIN
    UPDATE automations SET notification_route = 'none', notification_target_id = NULL
    WHERE bot_id = OLD.bot_id AND notification_target_id = OLD.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER cancel_unpaired_channel_work INSTEAD OF INSERT ON cancel_unpaired_channel_work
BEGIN
    UPDATE outbox_messages SET status = 'failed', error = 'channel is not paired', retry_at = 0
    WHERE bot_id = NEW.bot_id AND channel = NEW.platform AND status = 'pending' AND NOT EXISTS (
        SELECT 1 FROM configured_channel_addresses a
        WHERE a.bot_id = NEW.bot_id AND a.platform = NEW.platform
          AND a.account_id = outbox_messages.channel_context ->> 'accountId'
          AND a.peer = CASE WHEN NEW.platform = 'telegram'
              THEN coalesce('telegram:' || nullif(outbox_messages.channel_context ->> 'senderId', ''), outbox_messages.peer)
              ELSE outbox_messages.peer END
    );
    UPDATE channel_commands SET delivered_at = unixepoch() * 1000, answer = ''
    WHERE bot_id = NEW.bot_id AND peer LIKE NEW.platform || ':%' AND delivered_at IS NULL AND NOT EXISTS (
        SELECT 1 FROM configured_channel_addresses a
        WHERE a.bot_id = NEW.bot_id AND a.platform = NEW.platform
          AND a.account_id = channel_commands.channel_context ->> 'accountId'
          AND a.peer = CASE WHEN NEW.platform = 'telegram'
              THEN coalesce('telegram:' || nullif(channel_commands.channel_context ->> 'senderId', ''), channel_commands.peer)
              ELSE channel_commands.peer END
    );
    DELETE FROM telegram_callbacks
    WHERE NEW.platform = 'telegram' AND bot_id = NEW.bot_id AND consumed_at IS NULL AND NOT EXISTS (
        SELECT 1 FROM configured_channel_addresses a
        WHERE a.bot_id = NEW.bot_id AND a.platform = 'telegram'
          AND a.account_id = telegram_callbacks.channel_context ->> 'accountId'
          AND a.peer = 'telegram:' || (telegram_callbacks.channel_context ->> 'senderId')
    );
    DELETE FROM automation_notification_targets
    WHERE bot_id = NEW.bot_id AND platform = NEW.platform AND NOT EXISTS (
        SELECT 1 FROM configured_channel_addresses a
        WHERE a.bot_id = NEW.bot_id AND a.platform = NEW.platform
          AND a.account_id = automation_notification_targets.account_id AND a.peer = automation_notification_targets.peer
    );
END;
-- +goose StatementEnd

DROP INDEX outbox_messages_web_session;
CREATE TABLE web_notifications (
    id TEXT PRIMARY KEY,
    event_id TEXT NOT NULL UNIQUE,
    bot_id TEXT NOT NULL REFERENCES bots(id),
    session_id INTEGER NOT NULL REFERENCES sessions(id),
    source_submission_id TEXT NOT NULL REFERENCES submissions(id),
    body TEXT NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX web_notifications_session ON web_notifications (session_id);
INSERT INTO web_notifications (id, event_id, bot_id, session_id, source_submission_id, body, created_at)
SELECT CASE WHEN id LIKE 'web:%' THEN substr(id, 5) ELSE id END,
       event_id, bot_id, session_id, source_submission_id, body, created_at
FROM outbox_messages
WHERE channel = 'web' AND source_submission_id IS NOT NULL
ORDER BY rowid;
DELETE FROM outbox_messages WHERE channel = 'web';

-- 6. Restore sessions.is_child and channel_key prefixes.
ALTER TABLE sessions ADD COLUMN is_child INTEGER NOT NULL DEFAULT 0 CHECK (is_child IN (0, 1));
UPDATE sessions SET is_child = 1 WHERE parent_id IS NOT NULL;

UPDATE sessions SET channel_key = 'dream:' || (
  SELECT s.id FROM submissions s WHERE s.session_id = sessions.id AND s.source = 'dream' LIMIT 1
) WHERE EXISTS (SELECT 1 FROM submissions s WHERE s.session_id = sessions.id AND s.source = 'dream');
UPDATE sessions SET channel_key = (
  SELECT 'automation:' || r.automation_id || ':' || r.id FROM automation_runs r
  WHERE r.session_id = sessions.id ORDER BY r.created_at DESC, r.rowid DESC LIMIT 1
) WHERE id IN (SELECT session_id FROM automation_runs WHERE session_id IS NOT NULL);

DROP INDEX automation_runs_session;
ALTER TABLE automation_runs DROP COLUMN session_id;

-- 5. Restore task_sessions columns and sessions.scope_*.
CREATE TABLE task_sessions_old (
  id TEXT PRIMARY KEY,
  task_id TEXT NOT NULL REFERENCES tasks(id),
  bot_id TEXT NOT NULL REFERENCES bots(id),
  session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  turn_request_id TEXT NOT NULL DEFAULT '',
  is_primary INTEGER NOT NULL DEFAULT 0 CHECK (is_primary IN (0, 1)),
  state TEXT NOT NULL DEFAULT 'running' CHECK (state IN ('running', 'completed', 'failed', 'cancelled')),
  started_at INTEGER NOT NULL,
  ended_at INTEGER
) STRICT;
INSERT INTO task_sessions_old (id, task_id, bot_id, session_id, is_primary, started_at)
SELECT 'session:' || l.task_id || ':' || l.session_id, l.task_id, c.bot_id, l.session_id,
  NOT EXISTS (SELECT 1 FROM task_sessions o WHERE o.task_id = l.task_id
    AND (o.linked_at < l.linked_at OR o.linked_at = l.linked_at AND o.session_id < l.session_id)),
  l.linked_at
FROM task_sessions l JOIN sessions c ON c.id = l.session_id;
DROP TABLE task_sessions;
ALTER TABLE task_sessions_old RENAME TO task_sessions;
CREATE UNIQUE INDEX task_sessions_link ON task_sessions (task_id, session_id);
CREATE UNIQUE INDEX task_sessions_primary ON task_sessions (task_id) WHERE is_primary = 1;
CREATE INDEX task_sessions_session ON task_sessions (session_id);
CREATE INDEX task_sessions_task ON task_sessions (task_id, is_primary DESC, started_at, id);

ALTER TABLE sessions ADD COLUMN scope_task_id TEXT REFERENCES tasks(id) ON DELETE SET NULL;
ALTER TABLE sessions ADD COLUMN scope_generation INTEGER NOT NULL DEFAULT 0;
WITH RECURSIVE tree(id, task_id, generation) AS (
  SELECT responsible_session_id, id, generation FROM tasks WHERE responsible_session_id IS NOT NULL
  UNION ALL
  SELECT c.id, tree.task_id, tree.generation FROM sessions c JOIN tree ON c.parent_id = tree.id
)
UPDATE sessions SET
  scope_task_id = (SELECT task_id FROM tree WHERE tree.id = sessions.id),
  scope_generation = (SELECT generation FROM tree WHERE tree.id = sessions.id)
WHERE id IN (SELECT id FROM tree);
CREATE INDEX task_scoped_sessions ON sessions (scope_task_id, scope_generation) WHERE scope_task_id IS NOT NULL;

-- 4. Restore submissions.kind/producer/reply_* and task_wake_admission_snapshots.
ALTER TABLE submissions ADD COLUMN producer TEXT NOT NULL DEFAULT 'user'
  CHECK (producer IN ('user', 'sub_session', 'scheduler', 'plugin'));
ALTER TABLE submissions ADD COLUMN reply_channel TEXT NOT NULL DEFAULT '';
ALTER TABLE submissions ADD COLUMN reply_peer TEXT NOT NULL DEFAULT '';
ALTER TABLE submissions ADD COLUMN kind TEXT NOT NULL DEFAULT 'message'
  CHECK (kind IN ('message', 'session_result', 'wake', 'task_wake', 'context_reset'));

UPDATE submissions SET
  kind = CASE source
    WHEN 'task' THEN 'task_wake'
    WHEN 'wake' THEN 'wake'
    WHEN 'child' THEN 'session_result'
    WHEN 'reset' THEN 'context_reset'
    ELSE 'message'
  END,
  producer = CASE source
    WHEN 'parent' THEN 'sub_session'
    WHEN 'child' THEN 'sub_session'
    WHEN 'automation' THEN 'scheduler'
    WHEN 'dream' THEN 'scheduler'
    WHEN 'wake' THEN 'scheduler'
    WHEN 'task' THEN 'plugin'
    ELSE 'user'
  END,
  reply_channel = CASE WHEN source = 'user' AND instr(origin, ':') > 1
    THEN substr(origin, 1, instr(origin, ':') - 1) ELSE '' END,
  reply_peer = CASE WHEN source = 'user' AND instr(origin, ':') > 1
    THEN substr(origin, instr(origin, ':') + 1) ELSE '' END,
  origin = CASE
    WHEN origin <> '' THEN origin
    WHEN source IN ('parent', 'child') THEN 'task'
    WHEN source IN ('automation', 'dream') THEN source
    WHEN source = 'task' THEN 'web'
    ELSE 'unknown'
  END;

DROP INDEX submissions_one_unadmitted_task_wake;
DROP INDEX submissions_session_source;
DROP INDEX submissions_channel_ingress;
ALTER TABLE submissions DROP COLUMN source;

CREATE UNIQUE INDEX submissions_one_unadmitted_task_wake ON submissions (session_id)
WHERE kind = 'task_wake' AND status = 'pending' AND admitted_at IS NULL;
CREATE INDEX submissions_session_kind ON submissions (session_id, kind);
CREATE INDEX submissions_channel_ingress ON submissions (received_at)
WHERE producer = 'user' AND kind = 'message' AND reply_channel <> '' AND reply_peer <> '';

CREATE TABLE task_wake_admission_snapshots (
  submission_id TEXT PRIMARY KEY REFERENCES submissions(id) ON DELETE CASCADE,
  content TEXT NOT NULL,
  task_id TEXT REFERENCES tasks(id)
) STRICT;
-- +goose StatementBegin
CREATE TRIGGER release_task_wake_admission_snapshot AFTER UPDATE OF status ON submissions
WHEN NEW.kind = 'task_wake' AND NEW.status <> 'pending'
BEGIN
  DELETE FROM task_wake_admission_snapshots WHERE submission_id = NEW.id;
END;
-- +goose StatementEnd

-- 3. Restore separate operation and receipt tables.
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

-- 2. Restore release_unanswered_outbox_files trigger.
-- +goose StatementBegin
CREATE TRIGGER release_unanswered_outbox_files AFTER UPDATE OF status ON submissions
WHEN NEW.status = 'unanswered'
BEGIN DELETE FROM outbox_files WHERE submission_id = NEW.id AND outbox_id IS NULL; END;
-- +goose StatementEnd

-- 1. Restore questions.queued.
DROP INDEX questions_one_open;
ALTER TABLE questions ADD COLUMN queued INTEGER NOT NULL DEFAULT 0 CHECK (queued IN (0, 1));
CREATE UNIQUE INDEX questions_one_open ON questions (session_id) WHERE status = 'open' AND queued = 0;

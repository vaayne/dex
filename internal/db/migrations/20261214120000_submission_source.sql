-- +goose Up
-- One field names who produced a Session input. Origin keeps only the reply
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

-- +goose Down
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

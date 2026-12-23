-- +goose Up
-- Retire only answer inputs linked to old tool approvals. Admitted inputs and other actions keep their receipts.
UPDATE submissions SET status = 'unanswered', reason = 'stopped',
    settled_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE status = 'pending' AND admitted_at IS NULL
  AND id IN (SELECT answer_submission_id FROM questions WHERE action = 'tool');

UPDATE questions
SET approval = NULL,
    settled_at = CASE WHEN status IN ('open', 'answered') THEN CAST(unixepoch('subsec') * 1000 AS INTEGER) ELSE settled_at END,
    status = CASE WHEN status IN ('open', 'answered') THEN 'dismissed' ELSE status END
WHERE action = 'tool';

-- A Task wake can combine reasons. Remove only items bound to old event Monitor fires.
UPDATE submissions AS s SET (content, status, reason, settled_at) = (
    SELECT json_set(s.content, '$.items', json(remaining)),
        CASE WHEN remaining = '[]' THEN 'unanswered' ELSE s.status END,
        CASE WHEN remaining = '[]' THEN 'stopped' ELSE s.reason END,
        CASE WHEN remaining = '[]' THEN CAST(unixepoch('subsec') * 1000 AS INTEGER) ELSE s.settled_at END
    FROM (
        SELECT json_group_array(json(item.value)) AS remaining FROM json_each(s.content, '$.items') item
        WHERE NOT EXISTS (SELECT 1 FROM monitors m WHERE m.kind = 'event'
            AND m.session_id = s.session_id AND m.fire_submission_id = item.value ->> 'causeId'
            AND item.value ->> 'reason' = 'monitor_ended')
    )
)
WHERE s.source = 'task' AND s.status = 'pending' AND s.admitted_at IS NULL AND json_valid(s.content)
  AND EXISTS (SELECT 1 FROM json_each(s.content, '$.items') item JOIN monitors m
    ON m.fire_submission_id = item.value ->> 'causeId'
    WHERE m.kind = 'event' AND m.session_id = s.session_id AND item.value ->> 'reason' = 'monitor_ended');

UPDATE submissions AS s SET status = 'unanswered', reason = 'stopped',
    settled_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE s.source = 'wake' AND s.status = 'pending' AND s.admitted_at IS NULL
  AND EXISTS (SELECT 1 FROM monitors m WHERE m.kind = 'event'
    AND m.session_id = s.session_id AND (m.fire_submission_id = s.id
      OR substr(s.id, 1, length(m.id) + 9) = 'monitor:' || m.id || ':'));

UPDATE monitors SET state = 'cancelled', running = 0, outcome = 'Source protocol retired',
    updated_at = CAST(unixepoch('subsec') * 1000 AS INTEGER),
    ended_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE kind = 'event' AND state = 'scheduled';

UPDATE events SET trusted_bot_id = NULL WHERE trusted_bot_id IS NOT NULL;
DELETE FROM vault_entries WHERE kind = 'credential' AND owner = '' AND name GLOB 'plugin-source/*';

DROP TABLE bot_plugins;
DROP TABLE plugin_sources;
DROP TABLE plugins;

CREATE TABLE plugins (
    name TEXT PRIMARY KEY,
    package BLOB NOT NULL,
    digest TEXT NOT NULL,
    manifest TEXT NOT NULL CHECK (json_valid(manifest)),
    sources_enabled INTEGER NOT NULL DEFAULT 0 CHECK (sources_enabled IN (0, 1)),
    tools_enabled INTEGER NOT NULL DEFAULT 0 CHECK (tools_enabled IN (0, 1)),
    tools_config TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(tools_config)),
    generation INTEGER NOT NULL DEFAULT 1
) STRICT;

CREATE TABLE sources (
    id TEXT PRIMARY KEY,
    plugin_name TEXT NOT NULL REFERENCES plugins(name) ON DELETE CASCADE,
    name TEXT NOT NULL,
    enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    config TEXT NOT NULL CHECK (json_valid(config)),
    generation INTEGER NOT NULL DEFAULT 1,
    bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    mode TEXT NOT NULL DEFAULT 'collect' CHECK (mode IN ('collect', 'realtime', 'scheduled')),
    interval_seconds INTEGER NOT NULL DEFAULT 0 CHECK (interval_seconds >= 0 AND (mode <> 'scheduled' OR interval_seconds > 0)),
    preferences TEXT NOT NULL DEFAULT '',
    consumed_seq INTEGER NOT NULL DEFAULT 0,
    last_run INTEGER,
    last_error TEXT NOT NULL DEFAULT '',
    poll_cursor TEXT CHECK (poll_cursor IS NULL OR json_valid(poll_cursor)),
    polled_at INTEGER
) STRICT;
CREATE INDEX sources_by_plugin ON sources(plugin_name, name, id);
CREATE INDEX sources_by_bot ON sources(bot_id);

-- A batch admitted before revocation must stay revoked after the module is enabled again.
-- Both package upgrades and manual settings writes update this column.
-- +goose StatementBegin
CREATE TRIGGER revoke_plugin_source_generations AFTER UPDATE OF sources_enabled ON plugins
WHEN OLD.sources_enabled = 1 AND NEW.sources_enabled = 0
BEGIN
    UPDATE sources SET generation = generation + 1 WHERE plugin_name = NEW.name;
END;
-- +goose StatementEnd

CREATE UNIQUE INDEX sessions_event_source ON sessions(channel_key) WHERE channel_key GLOB 'event:*';

CREATE TABLE bot_plugin_tools (
    bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    plugin_name TEXT NOT NULL REFERENCES plugins(name) ON DELETE CASCADE,
    tool_name TEXT NOT NULL,
    PRIMARY KEY (bot_id, plugin_name, tool_name)
) STRICT;
CREATE INDEX bot_plugin_tools_by_plugin ON bot_plugin_tools(plugin_name, bot_id, tool_name);

-- These source IDs are historical identities. Deleting a subscription leaves its Events and batches readable.
ALTER TABLE events ADD COLUMN source_id TEXT;
ALTER TABLE events ADD COLUMN received_seq INTEGER;
ALTER TABLE events ADD COLUMN title TEXT NOT NULL DEFAULT '';
ALTER TABLE events ADD COLUMN summary TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX events_received_seq ON events(received_seq) WHERE received_seq IS NOT NULL;
CREATE INDEX events_by_source ON events(source_id, received_seq) WHERE source_id IS NOT NULL;
ALTER TABLE monitors ADD COLUMN matched_event_id TEXT REFERENCES events(id);
CREATE INDEX monitors_matched_event ON monitors(matched_event_id) WHERE matched_event_id IS NOT NULL;
CREATE VIEW monitor_event_matches AS
SELECT m.id AS monitor_id, (
    SELECT e.id FROM events e
    WHERE e.trusted_bot_id = m.bot_id AND e.trusted_bot_id IS NOT NULL
      AND e.namespace = (m.event_filter ->> 'namespace')
      AND e.event_type = (m.event_filter ->> 'eventType')
      AND e.revision = (m.event_filter ->> 'revision')
      AND e.occurred_at > 0 AND max(e.occurred_at, e.received_at) <= m.expires_at
      AND EXISTS (SELECT 1 FROM json_each(e.objects) o
          WHERE (o.value ->> 'type') = (m.event_filter ->> 'objectType')
            AND (o.value ->> 'key') = (m.event_filter ->> 'objectKey'))
    ORDER BY e.received_seq, e.id LIMIT 1
) AS event_id
FROM monitors m WHERE m.kind = 'event';

CREATE TABLE source_batches (
    id TEXT PRIMARY KEY,
    source_id TEXT NOT NULL,
    event_ids TEXT NOT NULL CHECK (json_type(event_ids) = 'array' AND json_array_length(event_ids) > 0),
    last_event_seq INTEGER NOT NULL,
    submission_id TEXT UNIQUE REFERENCES submissions(id) ON DELETE SET NULL,
    report_submission_id TEXT UNIQUE REFERENCES submissions(id) ON DELETE SET NULL,
    report_event_ids TEXT CHECK (report_event_ids IS NULL OR json_type(report_event_ids) = 'array'),
    report_reason TEXT NOT NULL DEFAULT '',
    attempts INTEGER NOT NULL DEFAULT 1,
    last_error TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    settled_at INTEGER
) STRICT;
CREATE UNIQUE INDEX source_batches_open ON source_batches(source_id) WHERE settled_at IS NULL;
CREATE INDEX source_batches_by_source ON source_batches(source_id, settled_at DESC);

DROP INDEX submissions_one_unadmitted_task_wake;
DROP INDEX submissions_session_source;
DROP INDEX submissions_channel_ingress;
ALTER TABLE submissions ADD COLUMN input_source TEXT NOT NULL DEFAULT 'user'
    CHECK (input_source IN ('user', 'parent', 'child', 'automation', 'dream', 'wake', 'task', 'reset', 'event', 'event_report'));
UPDATE submissions SET input_source = source WHERE source <> 'user';
ALTER TABLE submissions DROP COLUMN source;
ALTER TABLE submissions RENAME COLUMN input_source TO source;
CREATE UNIQUE INDEX submissions_one_unadmitted_task_wake ON submissions (session_id)
    WHERE source = 'task' AND status = 'pending' AND admitted_at IS NULL;
CREATE INDEX submissions_session_source ON submissions (session_id, source);
CREATE INDEX submissions_channel_ingress ON submissions (received_at)
    WHERE source = 'user' AND origin LIKE '%:%';

-- +goose Down
-- Restore the old schema. Restore a backup to recover permission and execution state.
DROP TABLE source_batches;
DROP INDEX sessions_event_source;
DROP VIEW monitor_event_matches;
DROP INDEX monitors_matched_event;
ALTER TABLE monitors DROP COLUMN matched_event_id;
DROP INDEX events_by_source;
DROP INDEX events_received_seq;
ALTER TABLE events DROP COLUMN summary;
ALTER TABLE events DROP COLUMN title;
ALTER TABLE events DROP COLUMN received_seq;
ALTER TABLE events DROP COLUMN source_id;
DROP TABLE bot_plugin_tools;
DROP TRIGGER revoke_plugin_source_generations;
DROP TABLE sources;
DROP TABLE plugins;

CREATE TABLE plugins (
    name TEXT PRIMARY KEY,
    package BLOB NOT NULL,
    digest TEXT NOT NULL,
    manifest TEXT NOT NULL CHECK (json_valid(manifest)),
    enabled INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    config TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(config)),
    generation INTEGER NOT NULL DEFAULT 1,
    hook_cursor INTEGER,
    hook_failures INTEGER NOT NULL DEFAULT 0,
    hook_error TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE TABLE plugin_sources (
    id TEXT PRIMARY KEY,
    plugin_name TEXT NOT NULL REFERENCES plugins(name) ON DELETE CASCADE,
    name TEXT NOT NULL,
    enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    config TEXT NOT NULL CHECK (json_valid(config)),
    generation INTEGER NOT NULL DEFAULT 1,
    task_bot_id TEXT NOT NULL DEFAULT '',
    hold_unmatched INTEGER NOT NULL CHECK (hold_unmatched IN (0, 1)),
    last_run INTEGER,
    last_error TEXT NOT NULL DEFAULT '',
    poll_cursor TEXT CHECK (poll_cursor IS NULL OR json_valid(poll_cursor)),
    polled_at INTEGER
) STRICT;
CREATE INDEX plugin_sources_by_plugin ON plugin_sources(plugin_name, name, id);
CREATE TABLE bot_plugins (
    bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    plugin_name TEXT NOT NULL REFERENCES plugins(name) ON DELETE CASCADE,
    PRIMARY KEY (bot_id, plugin_name)
) STRICT;
CREATE INDEX bot_plugins_by_plugin ON bot_plugins(plugin_name, bot_id);

DROP INDEX submissions_one_unadmitted_task_wake;
DROP INDEX submissions_session_source;
DROP INDEX submissions_channel_ingress;
ALTER TABLE submissions ADD COLUMN input_source TEXT NOT NULL DEFAULT 'user'
    CHECK (input_source IN ('user', 'parent', 'child', 'automation', 'dream', 'wake', 'task', 'reset'));
UPDATE submissions SET input_source = CASE WHEN source IN ('event', 'event_report') THEN 'wake' ELSE source END;
UPDATE submissions SET status = 'unanswered', reason = 'stopped',
    settled_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE source IN ('event', 'event_report') AND status = 'pending';
ALTER TABLE submissions DROP COLUMN source;
ALTER TABLE submissions RENAME COLUMN input_source TO source;
CREATE UNIQUE INDEX submissions_one_unadmitted_task_wake ON submissions (session_id)
    WHERE source = 'task' AND status = 'pending' AND admitted_at IS NULL;
CREATE INDEX submissions_session_source ON submissions (session_id, source);
CREATE INDEX submissions_channel_ingress ON submissions (received_at)
    WHERE source = 'user' AND origin LIKE '%:%';

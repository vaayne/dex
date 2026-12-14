-- +goose Up
-- 1. Purge legacy retired-telegram sessions so queries no longer carry compatibility filters.
DELETE FROM question_messages WHERE question_id IN (SELECT id FROM questions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'));
DELETE FROM questions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%');
DELETE FROM outbox_files WHERE outbox_id IN (SELECT id FROM outbox_messages WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'));
DELETE FROM outbox_messages WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%');
-- Keep a live message that named a retired input as its cause; the reference, not the message, is dead.
UPDATE outbox_messages SET source_submission_id = NULL
    WHERE source_submission_id IN (SELECT id FROM submissions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'));
-- A Monitor or background command cannot wake or resume without its source submission, and both
-- columns are NOT NULL, so these rows go with the input that created them.
DELETE FROM monitors WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%')
    OR source_submission_id IN (SELECT id FROM submissions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'))
    OR root_request_id IN (SELECT id FROM submissions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'));
DELETE FROM background_commands WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%')
    OR source_request_id IN (SELECT id FROM submissions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'));
DELETE FROM acp_attempts WHERE submission_id IN (SELECT id FROM submissions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'));
DELETE FROM acp_bindings WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%');
DELETE FROM main_turn_stops WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%');
DELETE FROM telegram_queue_acknowledgements WHERE submission_id IN (SELECT id FROM submissions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'));
DELETE FROM operations WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%');
UPDATE sessions SET parent_id = NULL WHERE parent_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%');
UPDATE sessions SET forked_from = NULL WHERE forked_from IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%');
UPDATE submissions SET parent_request_id = NULL WHERE parent_request_id IN (SELECT id FROM submissions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'));
DELETE FROM submissions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%');
DELETE FROM sessions WHERE channel_key LIKE 'retired-telegram:%';

-- 2. Drop external agent execution leases and tokens.
DROP TABLE task_execution_tokens;
DROP TABLE task_external_runs;

-- +goose Down
-- 2. Restore external agent execution leases and tokens.
CREATE TABLE task_external_runs (
  id TEXT PRIMARY KEY,
  task_id TEXT NOT NULL REFERENCES tasks(id),
  bot_id TEXT NOT NULL REFERENCES bots(id),
  harness TEXT NOT NULL,
  runner_id TEXT NOT NULL DEFAULT '',
  host_meta_json TEXT NOT NULL DEFAULT '{}',
  workspace_path TEXT NOT NULL DEFAULT '',
  git_branch TEXT NOT NULL DEFAULT '',
  external_session_id TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'running' CHECK (state IN ('running', 'completed', 'failed', 'stale', 'cancelled')),
  lease_epoch INTEGER NOT NULL DEFAULT 1,
  lease_expires_at INTEGER,
  lease_ttl_ms INTEGER NOT NULL DEFAULT 120000,
  last_heartbeat_at INTEGER,
  dispatch_id TEXT NOT NULL DEFAULT '',
  runner_enrollment TEXT NOT NULL DEFAULT '',
  started_at INTEGER NOT NULL,
  ended_at INTEGER,
  generation INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE UNIQUE INDEX task_external_runs_dispatch ON task_external_runs(dispatch_id) WHERE dispatch_id <> '';
CREATE INDEX task_external_runs_lease ON task_external_runs(lease_expires_at) WHERE state = 'running';
CREATE INDEX task_external_runs_task ON task_external_runs(task_id, started_at, id);

CREATE TABLE task_execution_tokens (
  token_hash TEXT PRIMARY KEY,
  task_id TEXT NOT NULL REFERENCES tasks(id),
  execution_id TEXT NOT NULL REFERENCES task_external_runs(id) ON DELETE CASCADE,
  lease_epoch INTEGER NOT NULL,
  revoked_at INTEGER,
  created_at INTEGER NOT NULL,
  dispatch_id TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE UNIQUE INDEX task_execution_token_dispatch ON task_execution_tokens(dispatch_id) WHERE dispatch_id <> '';
CREATE INDEX task_execution_tokens_exec ON task_execution_tokens(execution_id, lease_epoch);

-- 1. Deleted legacy retired-telegram sessions cannot be restored.

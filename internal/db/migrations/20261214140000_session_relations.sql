-- +goose Up
-- A Session has no identity of its own. parent_id makes a child and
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

-- +goose Down
ALTER TABLE sessions ADD COLUMN is_child INTEGER NOT NULL DEFAULT 0 CHECK (is_child IN (0, 1));
UPDATE sessions SET is_child = 1 WHERE parent_id IS NOT NULL;

UPDATE sessions SET channel_key = 'dream:' || (
  SELECT s.id FROM submissions s WHERE s.session_id = sessions.id AND s.source = 'dream' LIMIT 1
) WHERE EXISTS (SELECT 1 FROM submissions s WHERE s.session_id = sessions.id AND s.source = 'dream');
-- Each owned Session gets a per-run key, as the "new" mode used. A reused
-- Session takes the key of its newest run; the Down cannot tell the modes apart.
UPDATE sessions SET channel_key = (
  SELECT 'automation:' || r.automation_id || ':' || r.id FROM automation_runs r
  WHERE r.session_id = sessions.id ORDER BY r.created_at DESC, r.rowid DESC LIMIT 1
) WHERE id IN (SELECT session_id FROM automation_runs WHERE session_id IS NOT NULL);

DROP INDEX automation_runs_session;
ALTER TABLE automation_runs DROP COLUMN session_id;

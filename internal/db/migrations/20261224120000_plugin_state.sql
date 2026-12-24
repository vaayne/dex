-- +goose Up
-- Retire only pending answer inputs for the removed Plugin Tool approval.
UPDATE submissions SET status = 'unanswered', reason = 'stopped',
    settled_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE status = 'pending' AND admitted_at IS NULL
  AND id IN (SELECT answer_submission_id FROM questions WHERE action = 'plugin_approval');
UPDATE questions SET approval = NULL,
    settled_at = CASE WHEN status IN ('open', 'answered') THEN CAST(unixepoch('subsec') * 1000 AS INTEGER) ELSE settled_at END,
    status = CASE WHEN status IN ('open', 'answered') THEN 'dismissed' ELSE status END
WHERE action = 'plugin_approval';

ALTER TABLE plugins ADD COLUMN enabled INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1));
UPDATE plugins SET enabled = CASE
    WHEN json_type(manifest, '$.sources') = 'object' AND json_type(manifest, '$.tools') = 'object'
        THEN min(sources_enabled, tools_enabled)
    WHEN json_type(manifest, '$.sources') = 'object' THEN sources_enabled
    WHEN json_type(manifest, '$.tools') = 'object' THEN tools_enabled
    ELSE 0 END;
-- Revoke the Source generation when the unified switch turns Sources off.
UPDATE sources SET generation = generation + 1 WHERE plugin_name IN
    (SELECT name FROM plugins WHERE sources_enabled = 1 AND enabled = 0);
DROP TRIGGER revoke_plugin_source_generations;
ALTER TABLE plugins DROP COLUMN sources_enabled;
ALTER TABLE plugins DROP COLUMN tools_enabled;
ALTER TABLE plugins DROP COLUMN package;
ALTER TABLE plugins DROP COLUMN digest;
ALTER TABLE plugins DROP COLUMN manifest;
ALTER TABLE plugins DROP COLUMN script;
ALTER TABLE plugins DROP COLUMN generation;
ALTER TABLE bot_plugin_tools DROP COLUMN grant_token;

-- +goose StatementBegin
CREATE TRIGGER revoke_plugin_source_generations AFTER UPDATE OF enabled ON plugins
WHEN OLD.enabled = 1 AND NEW.enabled = 0
BEGIN
    UPDATE sources SET generation = generation + 1 WHERE plugin_name = NEW.name;
END;
-- +goose StatementEnd

-- +goose Down
-- Restore the columns. Compiled packages must be reinstalled after downgrade.
DROP TRIGGER revoke_plugin_source_generations;
ALTER TABLE plugins ADD COLUMN package BLOB NOT NULL DEFAULT X'';
ALTER TABLE plugins ADD COLUMN digest TEXT NOT NULL DEFAULT '';
ALTER TABLE plugins ADD COLUMN manifest TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(manifest));
ALTER TABLE plugins ADD COLUMN script BLOB;
ALTER TABLE plugins ADD COLUMN generation INTEGER NOT NULL DEFAULT 1;
ALTER TABLE plugins ADD COLUMN sources_enabled INTEGER NOT NULL DEFAULT 0 CHECK (sources_enabled IN (0, 1));
ALTER TABLE plugins ADD COLUMN tools_enabled INTEGER NOT NULL DEFAULT 0 CHECK (tools_enabled IN (0, 1));
ALTER TABLE bot_plugin_tools ADD COLUMN grant_token TEXT NOT NULL DEFAULT '';
ALTER TABLE plugins DROP COLUMN enabled;
-- +goose StatementBegin
CREATE TRIGGER revoke_plugin_source_generations AFTER UPDATE OF sources_enabled ON plugins
WHEN OLD.sources_enabled = 1 AND NEW.sources_enabled = 0
BEGIN
    UPDATE sources SET generation = generation + 1 WHERE plugin_name = NEW.name;
END;
-- +goose StatementEnd

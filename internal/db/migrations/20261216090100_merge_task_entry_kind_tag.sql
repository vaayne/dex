-- +goose Up
-- A Timeline entry has one kind. A tagged note takes its tag as the kind, the
-- initial brief note becomes a brief, and a review becomes a status entry.
DROP TRIGGER task_entries_no_update;
ALTER TABLE task_entries ADD COLUMN display TEXT NOT NULL DEFAULT 'note'
  CHECK (display IN ('note', 'brief', 'decision', 'handoff', 'update', 'artifact', 'status', 'assign', 'execution', 'external', 'tombstone'));
UPDATE task_entries SET display = CASE
  WHEN kind = 'note' AND meta_json = '{"brief":true}' THEN 'brief'
  WHEN kind = 'note' AND tag <> '' THEN tag
  WHEN kind = 'review' THEN 'status'
  ELSE kind END;
ALTER TABLE task_entries DROP COLUMN kind;
ALTER TABLE task_entries DROP COLUMN tag;
ALTER TABLE task_entries RENAME COLUMN display TO kind;
-- The source-event foreign key may clear event_id; it does not change provenance.
-- +goose StatementBegin
CREATE TRIGGER task_entries_no_update BEFORE UPDATE ON task_entries
WHEN NEW.id IS NOT OLD.id OR NEW.task_id IS NOT OLD.task_id OR NEW.seq IS NOT OLD.seq
  OR NEW.kind IS NOT OLD.kind OR NEW.actor_kind IS NOT OLD.actor_kind
  OR NEW.actor_bot_id IS NOT OLD.actor_bot_id OR NEW.actor_execution_id IS NOT OLD.actor_execution_id
  OR NEW.trust IS NOT OLD.trust OR NEW.meta_json IS NOT OLD.meta_json OR NEW.content IS NOT OLD.content
  OR NEW.created_at IS NOT OLD.created_at OR (NEW.event_id IS NOT OLD.event_id AND NEW.event_id IS NOT NULL)
BEGIN SELECT RAISE(ABORT, 'Task entries cannot be changed'); END;
-- +goose StatementEnd

-- +goose Down
-- The merge drops the review kind and the note tags, so it cannot be undone.
CREATE TEMP VIEW merge_task_entry_kind_tag_down AS SELECT 1 AS v;
-- +goose StatementBegin
CREATE TEMP TRIGGER merge_task_entry_kind_tag_down_trg INSTEAD OF INSERT ON merge_task_entry_kind_tag_down
BEGIN SELECT RAISE(ABORT, 'cannot downgrade after merging Task entry kind and tag'); END;
-- +goose StatementEnd
INSERT INTO merge_task_entry_kind_tag_down VALUES (1);

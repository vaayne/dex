-- +goose Up
-- Remove Owner Reviewer, clear retired attention reasons so reconcile re-evaluates
-- them once under stopped/stalled rules, and supersede unsent task-progress notices.
ALTER TABLE tasks DROP COLUMN reviewer_kind;

UPDATE tasks SET attention_reason = '', next_check_at = 0
WHERE status = 'in_progress'
  AND responsible_session_id IS NOT NULL
  AND attention_reason IN ('queued_stalled', 'execution_stalled', 'recovery_exhausted', 'wait_expired', 'delayed');

UPDATE outbox_messages SET status = 'superseded'
WHERE topic_key LIKE 'task-progress:%' AND status = 'pending' AND rendered_message = '';

-- +goose Down
-- Dropped reviewer_kind values, cleared legacy attention reasons, and superseded progress notices do not come back.
ALTER TABLE tasks ADD COLUMN reviewer_kind TEXT NOT NULL DEFAULT '' CHECK (reviewer_kind IN ('', 'owner', 'bot'));

-- +goose Up
-- Before explicit opt-in, a scheduled delivery Event was a dependency.
-- Preserve its original deadline, match and wake identity.
UPDATE monitors SET wait_for = 1
WHERE kind = 'event' AND state = 'scheduled' AND wait_for = 0
  AND EXISTS (
    SELECT 1 FROM task_inputs i JOIN tasks t ON t.id = i.task_id AND t.generation = i.generation
    WHERE i.submission_id = monitors.source_submission_id AND t.status = 'in_progress'
      AND t.responsible_session_id = monitors.session_id AND t.assignee_bot_id = monitors.bot_id
  );

-- +goose Down
-- Explicit Event waits omit deadlineAt.
UPDATE monitors SET wait_for = 0
WHERE kind = 'event' AND wait_for = 1 AND event_filter ->> 'deadlineAt' IS NOT NULL;

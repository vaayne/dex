-- +goose Up
-- Stop pending Task inputs whose bound Task generation has been superseded.
-- Startup recovery can then run native abort without admitting stale commands or wake
-- instructions. Bindings, admission markers, and the current generation stay intact.
UPDATE submissions
SET status = 'unanswered',
    reason = 'stopped',
    settled_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE status = 'pending'
  AND EXISTS (
    SELECT 1
    FROM task_inputs input
    JOIN tasks task ON task.id = input.task_id
    WHERE input.submission_id = submissions.id
      AND input.generation < task.generation
  );

-- +goose Down
-- Data-only no-op: stopped inputs stay stopped, so rollback cannot requeue old side effects.
SELECT 1;

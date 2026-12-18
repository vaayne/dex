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
-- Stopped stale inputs and their settlement times cannot be restored.
CREATE TEMP VIEW stop_superseded_task_inputs_down AS SELECT 1 AS v;
-- +goose StatementBegin
CREATE TEMP TRIGGER stop_superseded_task_inputs_down_trg INSTEAD OF INSERT ON stop_superseded_task_inputs_down
BEGIN SELECT RAISE(ABORT, 'cannot downgrade after stopping superseded Task inputs'); END;
-- +goose StatementEnd
INSERT INTO stop_superseded_task_inputs_down VALUES (1);

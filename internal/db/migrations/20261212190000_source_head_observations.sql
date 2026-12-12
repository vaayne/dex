-- +goose Up
ALTER TABLE events ADD COLUMN head_observed_at INTEGER NOT NULL DEFAULT 0 CHECK (head_observed_at >= 0);
CREATE INDEX source_head_observations ON events(
    namespace, (objects -> 0 ->> 'type'), (objects -> 0 ->> 'key'), head_observed_at DESC
) WHERE task_gate = 1 AND head_observed_at > 0;

-- +goose Down
DROP INDEX source_head_observations;
ALTER TABLE events DROP COLUMN head_observed_at;

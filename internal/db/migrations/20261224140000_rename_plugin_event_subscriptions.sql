-- +goose Up
-- SQLite updates dependent triggers and index expressions when it renames
-- tables and columns. Keep the existing indexes to avoid rebuilding them.
ALTER TABLE sources RENAME TO event_subscriptions;
ALTER TABLE source_batches RENAME TO event_batches;
ALTER TABLE events RENAME COLUMN source_id TO subscription_id;
ALTER TABLE event_batches RENAME COLUMN source_id TO subscription_id;

-- +goose Down
ALTER TABLE event_batches RENAME COLUMN subscription_id TO source_id;
ALTER TABLE events RENAME COLUMN subscription_id TO source_id;
ALTER TABLE event_batches RENAME TO source_batches;
ALTER TABLE event_subscriptions RENAME TO sources;

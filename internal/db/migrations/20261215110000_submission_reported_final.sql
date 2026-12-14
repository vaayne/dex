-- +goose Up
-- A final report ends its turn and already carried the outcome to the parent. The flag lets the
-- settlement of that turn skip the empty result that would repeat it.
ALTER TABLE submissions ADD COLUMN reported_final INTEGER NOT NULL DEFAULT 0 CHECK (reported_final IN (0, 1));

-- +goose Down
ALTER TABLE submissions DROP COLUMN reported_final;

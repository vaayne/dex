-- +goose Up
ALTER TABLE docker_runners ADD COLUMN image_id TEXT NOT NULL DEFAULT '';
ALTER TABLE docker_runners ADD COLUMN cpus REAL NOT NULL DEFAULT 0;
ALTER TABLE docker_runners ADD COLUMN memory_mb INTEGER NOT NULL DEFAULT 0;
ALTER TABLE docker_runners ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0;
UPDATE docker_runners SET created_at = (SELECT created_at FROM runners WHERE id = runner_id);

-- +goose Down
ALTER TABLE docker_runners DROP COLUMN created_at;
ALTER TABLE docker_runners DROP COLUMN memory_mb;
ALTER TABLE docker_runners DROP COLUMN cpus;
ALTER TABLE docker_runners DROP COLUMN image_id;

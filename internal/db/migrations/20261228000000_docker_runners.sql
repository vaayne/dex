-- +goose Up
CREATE TABLE docker_runner_hosts (
    runner_id TEXT PRIMARY KEY REFERENCES runners(id),
    image_id TEXT NOT NULL,
    origin TEXT NOT NULL
);

CREATE TABLE docker_runners (
    runner_id TEXT PRIMARY KEY REFERENCES runners(id),
    host_id TEXT NOT NULL REFERENCES docker_runner_hosts(runner_id),
    marker TEXT NOT NULL UNIQUE,
    container_id TEXT NOT NULL DEFAULT '',
    phase TEXT NOT NULL CHECK (phase IN ('creating', 'ready', 'deleting'))
);

-- +goose Down
DROP TABLE docker_runners;
DROP TABLE docker_runner_hosts;

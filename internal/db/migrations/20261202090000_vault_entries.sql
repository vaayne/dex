-- +goose Up
-- Values are age ciphertext. The identity stays in <data dir>/vault/identity.txt.
-- owner is the Bot ID for kind 'agent' and empty for other kinds. An 'mcp' name is the hex grant key.
CREATE TABLE vault_entries (
    kind TEXT NOT NULL CHECK (kind IN ('dex', 'agent', 'credential', 'mcp')),
    owner TEXT NOT NULL,
    name TEXT NOT NULL,
    ciphertext BLOB NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (kind, owner, name)
) STRICT;

-- Every write to a 'dex' or 'agent' entry bumps rev. Bots compare it to detect stale tool secrets.
CREATE TABLE vault_revision (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    rev INTEGER NOT NULL
) STRICT;
INSERT INTO vault_revision (id, rev) VALUES (1, 0);

-- +goose Down
DROP TABLE vault_revision;
DROP TABLE vault_entries;

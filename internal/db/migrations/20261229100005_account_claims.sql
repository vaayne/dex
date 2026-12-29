-- +goose Up
CREATE TABLE account_claims (
    digest BLOB PRIMARY KEY CHECK(length(digest)=32),
    name TEXT NOT NULL UNIQUE,
    role TEXT NOT NULL CHECK(role IN ('admin','user')),
    issued_by TEXT NOT NULL REFERENCES users(id),
    expires_at INTEGER NOT NULL
) STRICT;

-- Earlier account previews returned member credentials to the administrator.
-- Preserve the offline owner credential and never reactivate exposed tokens.
UPDATE user_tokens SET revoked_at=unixepoch()*1000
WHERE user_id<>'owner' AND revoked_at IS NULL;

-- +goose Down
CREATE TEMP TABLE reject_claim_downgrade (blocked INTEGER CHECK (blocked=0)) STRICT;
INSERT INTO reject_claim_downgrade SELECT 1 FROM users WHERE id<>'owner';
DROP TABLE reject_claim_downgrade;
DROP TABLE account_claims;

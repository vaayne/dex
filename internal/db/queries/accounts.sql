-- name: LegacyAccessAllowed :one
SELECT EXISTS(SELECT 1 FROM users WHERE id='owner' AND role='admin' AND disabled_at IS NULL)
    AND NOT EXISTS(SELECT 1 FROM users WHERE id<>'owner');

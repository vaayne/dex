-- +goose Up
CREATE TEMP TABLE reject_cross_user_session_lineage (violation INTEGER CHECK (violation=0)) STRICT;
INSERT INTO reject_cross_user_session_lineage
SELECT 1 WHERE EXISTS (
    SELECT 1 FROM sessions child JOIN sessions source
    ON source.id=child.parent_id OR source.id=child.forked_from
    WHERE child.user_id<>source.user_id
);
DROP TABLE reject_cross_user_session_lineage;

-- +goose StatementBegin
CREATE TRIGGER require_same_user_session_lineage BEFORE INSERT ON sessions
WHEN (NEW.parent_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM sessions WHERE id=NEW.parent_id AND user_id=NEW.user_id))
    OR (NEW.forked_from IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM sessions WHERE id=NEW.forked_from AND user_id=NEW.user_id))
BEGIN
    SELECT RAISE(ABORT,'Session lineage requires the same user');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER keep_session_user_and_lineage BEFORE UPDATE OF user_id,parent_id,forked_from ON sessions
WHEN NEW.user_id<>OLD.user_id
    OR (NEW.parent_id IS NOT OLD.parent_id AND NEW.parent_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM sessions WHERE id=NEW.parent_id AND user_id=NEW.user_id))
    OR (NEW.forked_from IS NOT OLD.forked_from AND NEW.forked_from IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM sessions WHERE id=NEW.forked_from AND user_id=NEW.user_id))
BEGIN
    SELECT RAISE(ABORT,'Session lineage requires the same user');
END;
-- +goose StatementEnd

-- +goose Down
CREATE TEMP TABLE reject_session_lineage_downgrade (blocked INTEGER CHECK (blocked=0)) STRICT;
INSERT INTO reject_session_lineage_downgrade SELECT 1 FROM users WHERE id<>'owner';
DROP TABLE reject_session_lineage_downgrade;
DROP TRIGGER keep_session_user_and_lineage;
DROP TRIGGER require_same_user_session_lineage;

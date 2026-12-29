-- +goose Up
ALTER TABLE event_subscriptions ADD COLUMN user_id TEXT NOT NULL DEFAULT 'owner';
ALTER TABLE event_subscriptions ADD COLUMN account_grant TEXT NOT NULL DEFAULT '';
ALTER TABLE events ADD COLUMN user_id TEXT NOT NULL DEFAULT 'owner';
ALTER TABLE events ADD COLUMN account_grant TEXT NOT NULL DEFAULT '';
-- An earlier preview may already have a personal Event Session.
CREATE TEMP TABLE reject_ambiguous_event_owner (blocked INTEGER CHECK (blocked = 0)) STRICT;
INSERT INTO reject_ambiguous_event_owner
SELECT 1 FROM sessions WHERE channel_key GLOB 'event:*'
GROUP BY substr(channel_key, 7, 36)
HAVING count(DISTINCT user_id) > 1;
DROP TABLE reject_ambiguous_event_owner;

UPDATE event_subscriptions SET user_id = coalesce((
  SELECT c.user_id FROM sessions c WHERE c.channel_key = 'event:' || event_subscriptions.id
), 'owner');

UPDATE events SET user_id = coalesce(
  (SELECT s.user_id FROM event_subscriptions s WHERE s.id = events.subscription_id),
  (SELECT c.user_id FROM sessions c WHERE events.namespace = 'source:' || substr(c.channel_key, 7)
    AND c.channel_key GLOB 'event:*'),
  'owner'
);

CREATE INDEX event_subscriptions_by_user ON event_subscriptions(user_id, plugin_name, name, id);

-- +goose Down
CREATE TEMP TABLE reject_account_event_downgrade (blocked INTEGER CHECK (blocked = 0)) STRICT;
INSERT INTO reject_account_event_downgrade SELECT 1 FROM users WHERE id<>'owner';
DROP TABLE reject_account_event_downgrade;

DROP INDEX event_subscriptions_by_user;
ALTER TABLE events DROP COLUMN account_grant;
ALTER TABLE events DROP COLUMN user_id;
ALTER TABLE event_subscriptions DROP COLUMN account_grant;
ALTER TABLE event_subscriptions DROP COLUMN user_id;

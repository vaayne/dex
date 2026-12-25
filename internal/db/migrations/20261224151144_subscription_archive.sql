-- +goose Up
CREATE TABLE subscription_articles (
  subscription_id TEXT NOT NULL REFERENCES event_subscriptions(id) ON DELETE CASCADE,
  article_id TEXT NOT NULL PRIMARY KEY,
  title TEXT NOT NULL,
  url TEXT NOT NULL,
  summary TEXT NOT NULL,
  published INTEGER NOT NULL,
  body TEXT NOT NULL,
  status TEXT NOT NULL
) STRICT;
CREATE INDEX subscription_articles_time ON subscription_articles(subscription_id, published DESC, article_id);
-- +goose Down
DROP TABLE subscription_articles;

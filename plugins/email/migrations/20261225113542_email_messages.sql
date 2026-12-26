-- +goose Up
CREATE TABLE email_messages (
    account TEXT NOT NULL REFERENCES event_subscriptions(id) ON DELETE CASCADE,
    message TEXT NOT NULL,
    received INTEGER NOT NULL,
    sender TEXT NOT NULL,
    reply_to TEXT NOT NULL,
    message_id TEXT NOT NULL,
    subject TEXT NOT NULL,
    body TEXT NOT NULL,
    truncated INTEGER NOT NULL,
    PRIMARY KEY (account, message)
) STRICT;
CREATE INDEX email_received ON email_messages(account, received DESC, message DESC);

-- +goose Down
DROP TABLE email_messages;

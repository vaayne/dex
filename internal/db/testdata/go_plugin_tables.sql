-- The tables of the legacy Go GitHub and Email plugins in their last shape, as plugin.Migrate made
-- them after the core migrations, with the versions that it recorded.
CREATE TABLE "plugin_github_review_pulls" (
  repository_id INTEGER NOT NULL CHECK (repository_id > 0),
  pull_number INTEGER NOT NULL CHECK (pull_number > 0),
  token TEXT NOT NULL,
  configuration_id TEXT NOT NULL,
  etag TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (repository_id, pull_number)
) STRICT;
CREATE TABLE "plugin_github_webhook_settings" (
  repository_id INTEGER PRIMARY KEY CHECK (repository_id > 0),
  secret TEXT NOT NULL CHECK (length(secret) BETWEEN 32 AND 256),
  issue_bot_id TEXT REFERENCES bots(id),
  hold_unmatched INTEGER NOT NULL DEFAULT 0 CHECK (hold_unmatched IN (0, 1))
) STRICT;
CREATE TABLE "plugin_email_sources" (
  id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64 AND id NOT GLOB '*[^a-z0-9-]*' AND id NOT GLOB '-*'),
  secret TEXT NOT NULL CHECK (length(secret) BETWEEN 32 AND 256),
  task_bot_id TEXT REFERENCES bots(id),
  hold_unmatched INTEGER NOT NULL DEFAULT 0 CHECK (hold_unmatched IN (0, 1))
) STRICT;
CREATE TABLE "plugin_email_imap_pulls" (
  source_id TEXT PRIMARY KEY REFERENCES "plugin_email_sources"(id) ON DELETE CASCADE,
  address TEXT NOT NULL CHECK (length(address) BETWEEN 1 AND 300),
  username TEXT NOT NULL CHECK (length(username) BETWEEN 1 AND 320),
  password TEXT NOT NULL CHECK (length(password) BETWEEN 1 AND 1024),
  folder TEXT NOT NULL CHECK (length(folder) BETWEEN 1 AND 255),
  configuration_id TEXT NOT NULL,
  uid_validity INTEGER NOT NULL DEFAULT 0,
  last_uid INTEGER NOT NULL DEFAULT 0
) STRICT;
INSERT OR IGNORE INTO enabled_plugins (name) VALUES ('github'), ('email');
INSERT INTO applied_plugin_migrations (plugin, version, applied_at) VALUES
  ('github', 0, 1), ('github', 1, 1), ('github', 2, 1), ('email', 0, 1), ('email', 1, 1), ('email', 2, 1);

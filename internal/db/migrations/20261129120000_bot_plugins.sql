-- +goose Up
-- The plugins that each Bot selected for tools. Deleting the Bot or the plugin removes the choice.
CREATE TABLE bot_plugins (
  bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
  plugin_name TEXT NOT NULL REFERENCES plugins(name) ON DELETE CASCADE,
  PRIMARY KEY (bot_id, plugin_name)
) STRICT;
CREATE INDEX bot_plugins_by_plugin ON bot_plugins(plugin_name, bot_id);

-- +goose Down
DROP TABLE bot_plugins;

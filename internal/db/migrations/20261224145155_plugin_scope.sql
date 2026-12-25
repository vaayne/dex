-- +goose Up
CREATE TABLE shared_plugin_tools (
    plugin_name TEXT NOT NULL REFERENCES plugins(name) ON DELETE CASCADE,
    tool_name TEXT NOT NULL,
    PRIMARY KEY (plugin_name, tool_name)
) STRICT;

CREATE TABLE blocked_plugin_tools (
    bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    plugin_name TEXT NOT NULL,
    tool_name TEXT NOT NULL,
    PRIMARY KEY (bot_id, plugin_name, tool_name),
    FOREIGN KEY (plugin_name, tool_name) REFERENCES shared_plugin_tools(plugin_name, tool_name) ON DELETE CASCADE
) STRICT;

CREATE VIEW effective_plugin_tools AS
SELECT bot_id, plugin_name, tool_name FROM bot_plugin_tools
UNION ALL
SELECT b.id, s.plugin_name, s.tool_name FROM bots b CROSS JOIN shared_plugin_tools s
WHERE NOT EXISTS (SELECT 1 FROM blocked_plugin_tools x
    WHERE x.bot_id = b.id AND x.plugin_name = s.plugin_name AND x.tool_name = s.tool_name);

-- +goose Down
DROP VIEW effective_plugin_tools;
DROP TABLE blocked_plugin_tools;
DROP TABLE shared_plugin_tools;

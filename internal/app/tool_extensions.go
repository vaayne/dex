package app

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/pluginhost"
)

// botPluginTools reads the plugin tools of a Bot when it opens. An error gives no plugin tools.
func botPluginTools(ctx context.Context, host *pluginhost.Service, botID string) []*engine.Extension {
	if host == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	extensions, err := host.ToolExtensions(ctx, botID)
	if err != nil {
		slog.ErrorContext(ctx, "load plugin tools", "agent", botID, "error", err)
		return nil
	}
	return extensions
}

func inputExtensions(input engine.Input) engine.ExtensionEdit {
	edit := engine.ExtensionEdit{RemoveWhenIdle: []string{"artifact-delivery", "artifact-publishing"}}
	switch {
	case input.Origin == "dream" || strings.Contains(input.Source, "/dream/"):
		edit.Remove = []string{"sessions", "session-reading", "monitors", "work-loop", "automations", "artifact-publishing", "artifact-tools", "outbox"}
		edit.Add = []string{"dream-message"}
		return edit
	case input.Automation:
		edit.Remove = []string{"automations", "outbox"}
		edit.Add = []string{"automation-check", "bots", "artifact-tools"}
	default:
		// A bound Automation uses this same selection. Handlers authorize each
		// call against its own receipt, not the current extension list.
		if input.FrontDesk {
			edit.Remove = append(edit.Remove, "work-loop")
			edit.Add = append(edit.Add, "front-desk")
		}
		edit.Add = append(edit.Add, "channel-read", "channel-manage", "ask-user", "outbox", "artifact-tools", "bots", "bot-manage")
		if !input.Child {
			edit.Add = append(edit.Add, "tasks")
		}
		edit.Add = append(edit.Add, "genui")
		edit.Plugins = true
	}
	if input.Child {
		// Remove any previously persisted Board selection too.
		edit.Remove = append(edit.Remove, "tasks")
		edit.Add = append(edit.Add, "child-rules", "child-outbox")
	}
	return edit
}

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
	dream := input.Origin == "dream" || strings.Contains(input.Source, "/dream/")
	interactive := !input.Automation && !dream
	var edit engine.ExtensionEdit
	if input.Automation {
		edit.Remove = append(edit.Remove, "automations", "outbox")
		edit.Add = append(edit.Add, "automation-check", "bots", "artifact-tools")
	}
	if input.Main {
		edit.Remove = append(edit.Remove, "work-loop")
		edit.Add = append(edit.Add, "front-desk")
	}
	if interactive {
		// A bound Automation shares this selection with active user turns.
		// The notify_user handler checks the source of each send.
		edit.Add = append(edit.Add, "channel-read", "channel-manage", "ask-user", "outbox", "artifact-tools", "bots", "bot-manage", "tasks", "genui")
		// Plugin tools write their receipts like Task tools, so they need the same writable inputs.
		edit.Plugins = true
	}
	switch {
	case input.Child:
		// Board roles stay scoped to the linked Task, not the parent Session.
		edit.Remove = append(edit.Remove, "tasks")
		edit.Add = append(edit.Add, "child-rules", "child-outbox")
		if input.ChildHasTask {
			edit.Add = append(edit.Add, "child-tasks")
		} else {
			edit.Remove = append(edit.Remove, "child-tasks")
		}
	case dream:
		edit = engine.ExtensionEdit{
			Remove: []string{"sessions", "session-reading", "monitors", "work-loop", "automations", "artifact-publishing", "artifact-tools", "outbox"},
			Add:    []string{"dream-message"},
		}
	}
	if input.Restricted {
		edit.Plugins = false
		edit.Remove = append(edit.Remove, "work-loop", "automations", "artifact-delivery", "artifact-publishing",
			"channel-read", "channel-manage", "outbox", "artifact-tools", "bots", "bot-manage")
	}
	edit.RemoveWhenIdle = []string{"artifact-delivery", "artifact-publishing"}
	return edit
}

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
	interactive := !input.Automation && !input.Child && !dream
	// Existing sessions persist their extension names. Remove the legacy file tool
	// on every fresh admission, but leave its registration available for recovery.
	edit := engine.ExtensionEdit{Remove: []string{"artifact-delivery"}}
	if input.Automation {
		edit.Remove = append(edit.Remove, "automations", "outbox")
		edit.Add = append(edit.Add, "automation-check", "bots", "artifact-publishing")
	}
	if input.Main {
		edit.Remove = append(edit.Remove, "work-loop")
		edit.Add = append(edit.Add, "front-desk")
	}
	if interactive {
		edit.Remove = append(edit.Remove, "artifact-publishing")
		edit.Add = append(edit.Add, "channel-read", "channel-manage", "ask-user", "outbox", "bots", "bot-manage", "tasks")
		// Plugin tools write their receipts like Task tools, so they need the same writable inputs.
		edit.Plugins = true
	}
	switch {
	case input.Child:
		edit = engine.ExtensionEdit{
			Remove: []string{"sessions", "work-loop", "front-desk", "automations", "outbox", "tasks", "artifact-delivery"},
			Add:    []string{"child-rules", "child-outbox", "artifact-publishing"},
		}
		if input.ChildHasTask {
			edit.Add = append(edit.Add, "child-tasks")
		} else {
			edit.Remove = append(edit.Remove, "child-tasks")
		}
		return edit
	case dream:
		return engine.ExtensionEdit{
			Remove: []string{"sessions", "session-reading", "monitors", "work-loop", "automations", "artifact-delivery", "artifact-publishing", "outbox"},
			Add:    []string{"dream-message"},
		}
	}
	return edit
}

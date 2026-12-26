package app

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/pluginhost"
)

// botPluginTools reads the plugin tools of a Bot when it opens. An error gives no plugin tools.
func botPluginTools(ctx context.Context, host *pluginhost.Service, rt engine.ExtensionRuntime) []*engine.Extension {
	if host == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	extensions, err := host.ToolExtensions(ctx, rt)
	if err != nil {
		slog.ErrorContext(ctx, "load plugin tools", "agent", rt.BotID, "error", err)
		return nil
	}
	return extensions
}

const pluginManagement = "plugin-management"

func inputExtensions(input engine.Input) engine.ExtensionEdit {
	var edit engine.ExtensionEdit
	switch {
	case strings.HasPrefix(input.Origin, "event"):
		edit.Remove = []string{"previews", "prompts"}
		return edit // The engine selects the Event extensions and scopes.
	case input.Origin == "dream" || strings.Contains(input.Source, "/dream/"):
		edit.Remove = []string{"sessions", "session-reading", "monitors", "work-loop", "automations", "artifact-tools", "outbox", "tasks", engine.TaskDeliveryToolsExtension, pluginManagement, "previews", "prompts"}
		edit.Add = []string{"dream-message"}
		return edit
	default:
		// All non-dream sessions share the same interactive toolset; handlers
		// authorize each call against its own receipt. Strip automation-check and
		// restore automations so persisted pre-upgrade Automation sessions work
		// seamlessly when the Owner joins the conversation.
		edit.Remove = append(edit.Remove, "automation-check")
		if input.FrontDesk && !input.Child {
			edit.Remove = append(edit.Remove, "work-loop")
			edit.Add = append(edit.Add, "front-desk")
		}
		edit.Add = append(edit.Add, "automations", "channel-read", "channel-manage", "ask-user", "outbox", "artifact-tools", "bots", "bot-manage", "providers", "tasks")
		if input.TaskDelivery {
			edit.Add = append(edit.Add, engine.TaskDeliveryToolsExtension)
		}
		edit.Add = append(edit.Add, "genui")
		edit.Plugins = true
		if input.OwnerInput {
			edit.Add = append(edit.Add, pluginManagement, "previews", "prompts")
		} else {
			edit.Remove = append(edit.Remove, pluginManagement, "previews", "prompts")
		}
	}
	switch {
	case input.Child:
		edit.Remove = append(edit.Remove, "work-loop", "front-desk")
		edit.Add = append(edit.Add, "child-rules", "child-outbox")
	case input.ReportToMain:
		edit.Add = append(edit.Add, "child-outbox")
	default:
		edit.Remove = append(edit.Remove, "child-outbox")
	}
	return edit
}

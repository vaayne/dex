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
		return edit // The engine selects the Event extensions and scopes.
	case input.Origin == "dream" || strings.Contains(input.Source, "/dream/"):
		edit.Remove = []string{"sessions", "session-reading", "monitors", "coordinator", "front-desk", "child-rules", "task-delivery", "work-loop", "automations", "artifact-tools", "outbox", "tasks", engine.TaskDeliveryToolsExtension, pluginManagement}
		edit.Add = []string{"dream-message"}
		return edit
	default:
		// All non-dream sessions share the same interactive toolset; handlers
		// authorize each call against its own receipt. Strip automation-check and
		// restore automations so persisted pre-upgrade Automation sessions work
		// seamlessly when the Owner joins the conversation.
		edit.Remove = append(edit.Remove, "automation-check")
		role := "work-loop"
		switch {
		case input.Child:
			role = "child-rules"
		case input.FrontDesk:
			role = "front-desk"
		case input.TaskDelivery:
			role = "task-delivery"
		}
		for _, name := range []string{"work-loop", "child-rules", "front-desk", "coordinator", "task-delivery"} {
			if name == role || (name == "coordinator" && role == "front-desk" && input.ProjectMain) {
				edit.Add = append(edit.Add, name)
			} else {
				edit.Remove = append(edit.Remove, name)
			}
		}
		edit.Add = append(edit.Add, "automations", "channel-read", "channel-manage", "ask-user", "outbox", "artifact-tools", "bots", "bot-manage", "providers", "tasks")
		if role == "task-delivery" {
			edit.Add = append(edit.Add, engine.TaskDeliveryToolsExtension)
		} else {
			edit.Remove = append(edit.Remove, engine.TaskDeliveryToolsExtension)
		}
		edit.Add = append(edit.Add, "genui")
		edit.Plugins = true
		if input.OwnerInput {
			edit.Add = append(edit.Add, pluginManagement)
		} else {
			edit.Remove = append(edit.Remove, pluginManagement)
		}
	}
	switch {
	case input.Child || input.ReportToMain:
		edit.Add = append(edit.Add, "child-outbox")
	default:
		edit.Remove = append(edit.Remove, "child-outbox")
	}
	return edit
}

package engine

import (
	"context"
	"fmt"
	"log/slog"
	"slices"

	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
	"github.com/recally-io/dex/internal/runner"
	"github.com/recally-io/dex/internal/vault"
)

// Extension is the native registration descriptor for tools, prompt sections, and hooks.
type Extension = durable.Extension

// ExtensionRuntime provides bot resources before recovery can execute tools.
type ExtensionRuntime struct {
	BotID, BotDir string
	Environment   func(context.Context, int64) (ToolEnvironment, error)
	Secrets       vault.Snapshot
	AcpTools      AcpTools
}

type ToolEnvironment struct {
	ID      string
	Vars    map[string]string
	Inherit bool
	Handle  runner.Handle
}

// ExtensionSet installs default extensions before the named built-ins to keep
// tool and prompt order stable. Optional extensions are available by name.
// Plugins are the JS plugin extensions of the Bot. An input with ExtensionEdit.Plugins
// selects them. Dex drops a plugin tool whose name another extension uses, because a later
// extension replaces a tool of the same name.
type ExtensionSet struct {
	Before   map[string][]*Extension
	Optional []*Extension
	Plugins  []*Extension
}

// install returns the default extensions and the names of the installed plugin extensions.
func (set ExtensionSet) install(registry harness.Registry, builtins []*Extension) ([]*Extension, []string, error) {
	all := slices.Concat(builtins, set.Optional, set.Plugins)
	for _, before := range set.Before {
		all = append(all, before...)
	}
	if err := checkToolHooks(all); err != nil {
		return nil, nil, err
	}
	defaults, err := set.installCore(registry, builtins)
	if err != nil {
		return nil, nil, err
	}
	used := map[string]bool{}
	for _, extension := range slices.Concat(defaults, set.Optional) {
		for _, tool := range extension.Tools {
			used[tool.Name] = true
		}
	}
	var names []string
	for _, plugin := range set.Plugins {
		kept := *plugin
		kept.Tools = nil
		for _, tool := range plugin.Tools {
			if used[tool.Name] {
				slog.Warn("plugin tool not installed: another tool has its name", "extension", plugin.Name, "tool", tool.Name)
				continue
			}
			used[tool.Name] = true
			kept.Tools = append(kept.Tools, tool)
		}
		if len(kept.Tools) == 0 {
			continue
		}
		if err := registry.Install(&kept); err != nil {
			return nil, nil, err
		}
		names = append(names, kept.Name)
	}
	return defaults, names, nil
}

func (set ExtensionSet) installCore(registry harness.Registry, builtins []*Extension) ([]*Extension, error) {
	var defaults []*Extension
	matches := 0
	for _, builtin := range builtins {
		if before, ok := set.Before[builtin.Name]; ok {
			matches++
			defaults = append(defaults, before...)
		}
		defaults = append(defaults, builtin)
	}
	if matches != len(set.Before) {
		return nil, fmt.Errorf("default extension placement refers to an unknown built-in")
	}
	for _, group := range [][]*Extension{defaults, set.Optional} {
		for _, extension := range group {
			for _, tool := range extension.Tools {
				if !slices.Contains(eagerTools, tool.Name) {
					tool.Deferred = true
				}
			}
			if err := registry.Install(extension); err != nil {
				return nil, err
			}
		}
	}
	return defaults, nil
}

// eagerTools are the built-in tools that every request offers up front. Every other built-in tool
// is deferred: tool_search and codemode find it. Keep this list short, because each name costs
// tokens in every request. Add the session queue control tools (session_stop, session_compact) when
// they are registered.
var eagerTools = []string{
	"read", "write", "edit", "bash", "codemode", "tool_search", "notify_user", "artifact_publish", "ask_user",
	"session_new", "session_send", "session_list", "session_set_cwd",
	"session_report", "monitor_create", "skill_read", "memory_source_read", "automation_report",
}

// ExtensionEdit selects installed extensions by their persisted names. Plugins adds the
// plugin extensions that the Bot has now.
type ExtensionEdit struct {
	Add, Remove []string
	Plugins     bool
}

func (edit ExtensionEdit) native() *harness.ExtensionEdit {
	names := func(list []string) []*Extension {
		if len(list) == 0 {
			return nil
		}
		out := make([]*Extension, 0, len(list))
		for _, name := range list {
			out = append(out, &Extension{Name: name})
		}
		return out
	}
	// No input removes the tool gate, regardless of the application selection.
	remove := slices.DeleteFunc(slices.Clone(edit.Remove), func(name string) bool { return name == ToolGateExtension })
	return &harness.ExtensionEdit{Add: names(edit.Add), Remove: names(remove)}
}

// Both runtimes select the same Dex extensions. ACP passes no plugin source: only
// native calls can pin a plugin, and ACP still requires an explicit descriptor.
func (a *Bots) inputExtensionEdit(input Input, pluginBot string) ExtensionEdit {
	if a.config.InputExtensions == nil {
		return ExtensionEdit{}
	}
	edit := a.config.InputExtensions(input)
	if edit.Plugins && pluginBot != "" {
		edit.Add = append(edit.Add, a.pluginExtensions(pluginBot)...)
	}
	return edit
}

// pluginExtensions returns the plugin extension names of the open Bot. An input after a reload
// gets the new names.
func (a *Bots) pluginExtensions(botID string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if res := a.resources[botID]; res != nil {
		return slices.Clone(res.plugins)
	}
	return nil
}

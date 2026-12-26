package engine_test

import (
	"encoding/json/v2"
	"slices"
	"testing"

	"github.com/vaayne/dex/internal/durable/harness"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
	tasktools "github.com/vaayne/dex/internal/task/tools"
)

func TestUserKeepsRolesFromSavedExtensionSelections(t *testing.T) {
	t.Parallel()
	const interactive = `"automations","channel-read","channel-manage","ask-user","outbox","artifact-tools","bots","bot-manage","providers"`
	for _, tc := range []struct {
		name, saved string
		roles       []string
	}{
		{"Main", `{"remove":["automation-check","work-loop"],"add":["front-desk",` + interactive + `,"tasks","genui"]}`, []string{"front-desk"}},
		{"Web", `{"remove":["automation-check"],"add":[` + interactive + `,"tasks","genui"]}`, []string{"work-loop"}},
		{"Child", `{"remove":["automation-check","tasks"],"add":[` + interactive + `,"genui","child-rules","child-outbox"]}`, []string{"work-loop", "child-rules"}},
		{"Dream", `{"remove":["sessions","session-reading","monitors","work-loop","automations","artifact-tools","outbox"],"add":["dream-message"]}`, nil},
		{"CLI", `["dex-local-acp"]`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given an extension selection saved before the prompt change.
			var selection harness.ExtensionSelection
			if err := json.Unmarshal([]byte(tc.saved), &selection); err != nil {
				t.Fatal(err)
			}
			// When PiG resolves it using the current engine and the Session extensions.
			agent := engine.ResolveSavedAgent(t, func(rt engine.ExtensionRuntime) engine.ExtensionSet {
				return engine.ExtensionSet{
					Before: map[string][]*engine.Extension{
						"vault":          {session.Extension(rt.BotID, rt.CLITools, session.Handlers{})},
						"memory-context": {session.WorkLoopExtension(rt.CLITools)},
					},
					Optional: []*engine.Extension{
						session.FrontDeskExtension(rt.CLITools), session.ChildExtension(rt.CLITools), session.GenUIExtension(),
						session.DreamMessageExtension(rt.BotID, rt.CLITools, nil),
						tasktools.TaskExtension(rt.BotID, rt.CLITools, tasktools.TaskTools{}),
					},
				}
			}, &selection)
			// Then PiG preserves each saved role and the CLI's exact selection.
			var names, roles []string
			for _, ext := range agent.Extensions {
				names = append(names, ext.Name)
			}
			if tc.name == "CLI" {
				if !slices.Equal(names, []string{"dex-local-acp"}) || len(agent.Sections) != 0 {
					t.Fatalf("saved CLI resolved to %v with %d prompt sections", names, len(agent.Sections))
				}
				return
			}
			sections := map[string]bool{}
			for _, section := range agent.Sections {
				sections[section.Key] = true
				switch section.Key {
				case "work-loop", "front-desk", "child-rules":
					roles = append(roles, section.Key)
				}
			}
			if !slices.Equal(roles, tc.roles) || !sections["memory"] || !sections["agent-memory"] || !sections["memory-rules"] || !slices.Contains(names, "memory-context") {
				t.Fatalf("roles %v, want %v, extensions %v, sections %v", roles, tc.roles, names, sections)
			}
			interactive := tc.name != "Dream"
			if sections["dex-guide"] != interactive || slices.Contains(names, "genui") != interactive || slices.Contains(names, "dream-message") == interactive ||
				slices.Contains(names, "tasks") != (tc.name == "Main" || tc.name == "Web") {
				t.Fatalf("saved %s resolved to %v, sections %v", tc.name, names, sections)
			}
		})
	}
}

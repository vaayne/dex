package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
	"github.com/recally-io/dex/internal/vault"
)

func beforeToolExtension(name string) *Extension {
	return &Extension{Name: name, Hooks: []durable.HookRegistration{harness.Hook(harness.ToolTask, &harness.ToolHooks{
		BeforeTool: func(context.Context, harness.ToolHookCall, harness.HookApi) (*harness.BeforeToolResult, error) {
			return nil, nil
		},
	})}}
}

func TestOnlyTheToolGateDecidesToolCalls(t *testing.T) {
	t.Parallel()
	gate := toolGateExtension("bot", func(context.Context, GateCall) (string, error) { return "", nil }, vault.Snapshot{})
	builtins := []*Extension{{Name: "core"}, gate}

	// Given the gate alone, the extensions install.
	if _, _, err := (ExtensionSet{}).install(harness.CreateRegistry(), builtins); err != nil {
		t.Fatal(err)
	}
	// When another extension has a beforeTool hook, the Bot does not open, so no hook can change the
	// arguments after the gate or park a call.
	for name, set := range map[string]ExtensionSet{
		"optional": {Optional: []*Extension{beforeToolExtension("extra")}},
		"plugin":   {Plugins: []*Extension{beforeToolExtension("plugin-notes")}},
		"before":   {Before: map[string][]*Extension{"core": {beforeToolExtension("early")}}},
	} {
		if _, _, err := set.install(harness.CreateRegistry(), builtins); err == nil || !strings.Contains(err.Error(), "beforeTool") {
			t.Fatalf("%s: %v", name, err)
		}
	}

	// And no input removes the gate.
	edit := ExtensionEdit{Remove: []string{ToolGateExtension, "extra"}}.native()
	if len(edit.Remove) != 1 || edit.Remove[0].Name != "extra" {
		t.Fatalf("removed: %+v", edit.Remove)
	}
}

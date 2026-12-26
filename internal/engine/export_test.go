package engine

import (
	"context"
	"testing"

	"github.com/vaayne/dex/internal/durable"
	"github.com/vaayne/dex/internal/durable/harness"
	"github.com/vaayne/dex/internal/vault"
)

func BuiltInSchemaExtensions() []*Extension {
	coding := codingTools(nil, 0, vault.Snapshot{})
	return []*Extension{
		toolSearchExtension(),
		coding,
		runnerCodingTools(CLITools{}, nil, coding),
		(&memoryRepo{}).Extension("bot", CLITools{}, vault.Snapshot{}),
	}
}

// ResolveSavedAgent runs PiG resolution against today's Bot defaults without submitting input.
func ResolveSavedAgent(t *testing.T, extensions func(ExtensionRuntime) ExtensionSet, selection *harness.ExtensionSelection) durable.Agent {
	t.Helper()
	a := coreEngine(t, Config{Extensions: func(_ context.Context, runtime ExtensionRuntime) ExtensionSet {
		return extensions(runtime)
	}})
	if _, err := a.harness(t.Context(), "bot"); err != nil {
		t.Fatal(err)
	}
	catalog := a.resources["bot"].cli
	return harness.ResolveAgent(&harness.AgentState{Extensions: selection}, catalog.registry, durable.Settings{Extensions: catalog.defaults}, func(err error, ext string) {
		t.Errorf("resolve extension %s: %v", ext, err)
	})
}

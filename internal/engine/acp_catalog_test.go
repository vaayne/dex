package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/acpproc/acptest"
)

func TestUserGetsAcpModesAndCommandsAlreadyReportedAtDiscovery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, before, result, want string
	}{
		{"notification", `update '{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"setup"}]}'`, "", "setup"},
		{"response", `update '{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"setup"}]}'`, `,"availableCommands":[{"name":"response"}]`, "response"},
		{"absent", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			program := filepath.Join(t.TempDir(), "fixture")
			fixture := acptest.Probe(acptest.V2, `"result":{"sessionId":"probe","configOptions":[{"configId":"mode","type":"select","options":[{"value":"review","name":"Review"}]}]`+tc.result+`}`)
			fixture = strings.Replace(fixture, "request_id=2\n", "session=probe\n"+tc.before+"\nrequest_id=2\n", 1)
			fixture += "update '{\"sessionUpdate\":\"available_commands_update\",\"availableCommands\":[{\"name\":\"late\"}]}'\n"
			if err := os.WriteFile(program, []byte(fixture), 0o700); err != nil {
				t.Fatal(err)
			}
			catalog := newCatalog(false, "")
			t.Cleanup(func() { _ = catalog.Close() })
			const provider = "fixture"
			op, err := catalog.ConfigureAsync(t.Context(), []ProviderSettings{{ID: provider, API: "acp", Command: program, Args: "acp"}})
			if err != nil {
				t.Fatal(err)
			}
			if failures, err := op.Wait(t.Context()); err != nil || len(failures) != 0 {
				t.Fatalf("discovery: %v, %v", failures, err)
			}
			if modes := catalog.ACPModes(provider); !slices.Equal(modes, []ACPMode{{ID: "review", Name: "Review"}}) || !catalog.ACPCanSteer(provider) {
				t.Fatalf("ACP discovery: modes = %v, can steer = %t", modes, catalog.ACPCanSteer(provider))
			}
			var want []ACPCommand
			if tc.want != "" {
				want = []ACPCommand{{Name: tc.want}}
			}
			if got := catalog.ACPCommands(provider); !slices.Equal(got, want) {
				t.Fatalf("commands reported before discovery finished = %v; want %v", got, want)
			}
			live := []ACPCommand{{Name: "live"}}
			if !catalog.UpdateACPRuntime(provider, true, nil, live) || catalog.UpdateACPRuntime(provider, true, nil, live) ||
				catalog.UpdateACPRuntime(provider, true, nil, nil) || !slices.Equal(catalog.ACPCommands(provider), live) {
				t.Fatal("the catalog must keep a new command list and ignore an identical or omitted list")
			}
			modes := []ACPMode{{ID: "auto", Name: "Auto"}}
			if !catalog.UpdateACPRuntime(provider, true, modes, nil) || catalog.UpdateACPRuntime(provider, true, modes, nil) ||
				!slices.Equal(catalog.ACPModes(provider), modes) || !slices.Equal(catalog.ACPCommands(provider), live) {
				t.Fatal("a change to modes alone must update the catalog without changing commands")
			}
			if !catalog.UpdateACPRuntime(provider, false, nil, []ACPCommand{}) || catalog.ACPCanSteer(provider) || len(catalog.ACPCommands(provider)) != 0 {
				t.Fatal("an explicit empty list and v1 capability must replace the runtime report")
			}
		})
	}
}

// Package enginetest builds execution fixtures for upgrade tests.
package enginetest

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/vault/vaulttest"
)

// LegacyCLI writes a real PiG turn and applies the wire tags from older Dex
// versions to this isolated fixture before the first upgrade.
func LegacyCLI(t *testing.T, dir string, control *sql.DB) int64 {
	t.Helper()
	ctx := t.Context()
	bots, err := engine.New(engine.Config{DataDir: dir, Home: t.TempDir(), BaseEnv: map[string]string{"PATH": "/usr/bin:/bin"}, Vault: vaulttest.Open(t, control, dir),
		CLITurn: func(_ context.Context, _ engine.CLIRequest, stream engine.CLIStream) (string, string) {
			stream.OnTool(engine.CLIToolUpdate{ID: "read", Name: "mcp__dex__task_list", Status: "completed", Output: new("old tool result")})
			return "previous reply", ""
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bots.Close(context.Background()) })
	if _, err := bots.Catalog.ConfigureAsync(ctx, []engine.ProviderSettings{{ID: "retired", API: "oar", Command: "unused", Args: "demo", Models: []string{"m"}}}); err != nil {
		t.Fatal(err)
	}
	options := engine.Options{CLI: true, Model: engine.ModelRef{Provider: "retired", ModelID: "m"}, RunnerID: "local"}
	ref, err := bots.Create(ctx, "default", options)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := bots.Submit(ctx, ref, engine.Input{Options: options, Kind: "message", Origin: "web", Content: "previous question", RequestID: "old"})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := sub.Wait(ctx); err != nil || result.Answer != "previous reply" {
		t.Fatal(result, err)
	}
	if err := bots.Close(ctx); err != nil {
		t.Fatal(err)
	}
	store, err := sql.Open("sqlite", filepath.Join(dir, "agents", "default", "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.ExecContext(ctx, `UPDATE entries SET record=replace(replace(replace(replace(replace(record,'"cli":','"acp":'),'"oar"','"acp"'),'dex.cli_tool','dex.acp_tool'),'"cli:','"acp:'),'"CLI: ','"ACP: ')`); err != nil {
		t.Fatal(err)
	}
	var inputs, tools int
	if err := store.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE record LIKE '%"acp":%'), count(*) FILTER (WHERE record LIKE '%dex.acp_tool%' AND record LIKE '%"acp"%') FROM entries`).Scan(&inputs, &tools); err != nil || inputs == 0 || tools == 0 {
		t.Fatalf("legacy PiG fixture: inputs=%d, tool replies=%d, err=%v", inputs, tools, err)
	}
	return ref.ID
}

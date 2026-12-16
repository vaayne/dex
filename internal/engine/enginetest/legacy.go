// Package enginetest builds execution fixtures for upgrade tests.
package enginetest

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/vault/vaulttest"
)

// LegacyCLI stops two real PiG turns before they can project their CLI receipts.
// Only the isolated fixture uses the wire tags from the previous release.
func LegacyCLI(t *testing.T, dir, project string, control *sql.DB) (int64, int64) {
	t.Helper()
	ctx := t.Context()
	placed := make(chan struct{}, 1)
	bots, err := engine.New(engine.Config{DataDir: dir, Home: t.TempDir(), BaseEnv: map[string]string{"PATH": "/usr/bin:/bin"}, Vault: vaulttest.Open(t, control, dir),
		CLITurn: func(ctx context.Context, req engine.CLIRequest, stream engine.CLIStream) (string, string) {
			if req.RequestID != "old" {
				placed <- struct{}{}
				<-ctx.Done()
				return "", engine.CLIUnknownOutcome
			}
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
	options := engine.Options{CLI: true, Model: engine.ModelRef{Provider: "retired", ModelID: "m"}, RunnerID: "local", Cwd: project}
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
	other, err := bots.Create(ctx, "default", options)
	if err != nil {
		t.Fatal(err)
	}
	for request, target := range map[string]engine.Ref{"saved": ref, "lost": other} {
		if _, err := bots.Submit(ctx, target, engine.Input{Options: options, Kind: "message", Origin: "web", Content: request + " question", RequestID: request}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-placed:
		case <-time.After(15 * time.Second):
			t.Fatalf("%s did not reach the CLI", request)
		}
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
	var pending int
	if err := store.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE status='placed'`).Scan(&pending); err != nil || pending != 2 {
		t.Fatalf("placed CLI inputs=%d, err=%v", pending, err)
	}
	var inputs, tools int
	if err := store.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE record LIKE '%"acp":%'), count(*) FILTER (WHERE record LIKE '%dex.acp_tool%' AND record LIKE '%"acp"%') FROM entries`).Scan(&inputs, &tools); err != nil || inputs != 3 || tools == 0 {
		t.Fatalf("legacy PiG fixture: inputs=%d, tool replies=%d, err=%v", inputs, tools, err)
	}
	return ref.ID, other.ID
}

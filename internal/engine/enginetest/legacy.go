// Package enginetest builds execution fixtures for upgrade tests.
package enginetest

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/vault/vaulttest"
)

// LegacyCLI stops two real PiG turns before they can project their CLI receipts.
// Only the isolated fixture uses the wire tags from the previous release.
func LegacyCLI(t *testing.T, dir, workdir string, control *sql.DB) (int64, int64) {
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
	options := engine.Options{CLI: true, Model: engine.ModelRef{Provider: "retired", ModelID: "m"}, RunnerID: "local", Cwd: workdir}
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
	if _, err := control.ExecContext(ctx, `UPDATE exec_entries SET record=replace(replace(replace(replace(replace(record,'"cli":','"acp":'),'"oar"','"acp"'),'dex.cli_tool','dex.acp_tool'),'"cli:','"acp:'),'"CLI: ','"ACP: ')`); err != nil {
		t.Fatal(err)
	}
	var pending int
	if err := control.QueryRowContext(ctx, `SELECT count(*) FROM exec_submissions WHERE status='placed'`).Scan(&pending); err != nil || pending != 2 {
		t.Fatalf("placed CLI inputs=%d, err=%v", pending, err)
	}
	var inputs, tools int
	if err := control.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE record LIKE '%"acp":%'), count(*) FILTER (WHERE record LIKE '%dex.acp_tool%' AND record LIKE '%"acp"%') FROM exec_entries`).Scan(&inputs, &tools); err != nil || inputs != 3 || tools == 0 {
		t.Fatalf("legacy PiG fixture: inputs=%d, tool replies=%d, err=%v", inputs, tools, err)
	}
	return ref.ID, other.ID
}

// LegacyState builds a split v3 Bot database from a single-Bot execution fixture.
// The caller closes the returned connection before starting Dex.
func LegacyState(t *testing.T, path, seed, schemaDir string) *sql.DB {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = legacy.Close() })
	legacy.SetMaxOpenConns(1)
	run := func(query string, args ...any) {
		t.Helper()
		if _, err := legacy.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	run("create table durable_schema(singleton integer primary key,version integer) strict;insert into durable_schema values(1,3)")
	for _, v := range []string{"v1.sql", "v2.sql", "v3.sql"} {
		raw, e := os.ReadFile(filepath.Join(schemaDir, v)) //nolint:gosec // Tests select the tracked SQLite schemas.
		if e != nil {
			t.Fatal(e)
		}
		run(string(raw))
	}
	if seed != "" {
		run("attach ? as seed", "file:"+seed+"?mode=ro")
		run("update durable_metadata set (next_id,next_seq)=(select next_id,next_seq from seed.durable_metadata)")
		run("insert into record_ids select id,record_type from seed.exec_record_ids")
		for _, table := range []string{"conversations", "tasks", "submissions", "entries", "documents", "document_revisions"} {
			run("insert into " + table + " select * from seed.exec_" + table)
		}
		run("detach seed")
	}
	return legacy
}

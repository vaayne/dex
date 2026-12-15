package runner_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/runner"
)

func TestUserResolvesRunnerByIDNameOrLocal(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)

	// Given saved Runners including a legacy UUID, a short slug, and two Runners sharing a name.
	const legacyUUID = "01a1fd71-fd87-707f-8611-e203e595c4ba"
	for _, r := range []sqlc.CreateRunnerParams{
		{ID: legacyUUID, Name: "Prod Linux", Kind: string(runner.KindRunner), Config: "{}", CreatedAt: 1, UpdatedAt: 1},
		{ID: "mac-mini", Name: "Mac Mini", Kind: string(runner.KindSSH), Config: `{"host":"macmini"}`, CreatedAt: 2, UpdatedAt: 2},
		{ID: "dev-1", Name: "Dev Box", Kind: string(runner.KindSSH), Config: `{"host":"dev1"}`, CreatedAt: 3, UpdatedAt: 3},
		{ID: "dev-2", Name: "dev box", Kind: string(runner.KindSSH), Config: `{"host":"dev2"}`, CreatedAt: 4, UpdatedAt: 4},
		{ID: "alias-target", Name: "mac-mini", Kind: string(runner.KindRunner), Config: "{}", CreatedAt: 5, UpdatedAt: 5},
	} {
		if _, err := q.CreateRunner(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	// Empty / whitespace stays empty so callers keep their own empty semantics.
	for _, blank := range []string{"", "   ", "\t\n"} {
		res, err := runner.ResolveRunner(ctx, q, blank)
		if err != nil || res.ID != "" || res.Kind != "" {
			t.Fatalf("ResolveRunner(%q) = %+v, %v; want zero Resolved", blank, res, err)
		}
	}

	// "local" resolves case-insensitively to canonical LocalID.
	for _, localRef := range []string{"local", "LOCAL", "  Local  "} {
		res, err := runner.ResolveRunner(ctx, q, localRef)
		if err != nil || res.ID != runner.LocalID || res.Name != runner.LocalID || res.Kind != runner.KindLocal {
			t.Fatalf("ResolveRunner(%q) = %+v, %v; want local", localRef, res, err)
		}
	}

	// Exact ID matches take precedence over another Runner's name.
	res, err := runner.ResolveRunner(ctx, q, "mac-mini")
	if err != nil || res.ID != "mac-mini" || res.Name != "Mac Mini" || res.Kind != runner.KindSSH {
		t.Fatalf("exact ID match = %+v, %v", res, err)
	}
	res, err = runner.ResolveRunner(ctx, q, " "+legacyUUID+" ")
	if err != nil || res.ID != legacyUUID || res.Name != "Prod Linux" {
		t.Fatalf("legacy UUID match = %+v, %v", res, err)
	}

	// Unique case-insensitive name resolves to canonical ID.
	res, err = runner.ResolveRunner(ctx, q, "  prod linux ")
	if err != nil || res.ID != legacyUUID || res.Name != "Prod Linux" {
		t.Fatalf("unique name match = %+v, %v", res, err)
	}

	// Ambiguous duplicate names are rejected and list all candidate names and IDs.
	_, err = runner.ResolveRunner(ctx, q, "DEV BOX")
	if !errors.Is(err, runner.ErrAmbiguous) {
		t.Fatalf("duplicate name err = %v, want ErrAmbiguous", err)
	}
	for _, want := range []string{"Dev Box (dev-1)", "dev box (dev-2)", "runner_list"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("ambiguous error %q missing %q", err.Error(), want)
		}
	}

	// Unknown ID/name fails with ErrNotFound and hints runner_list.
	_, err = runner.ResolveRunner(ctx, q, "no-such-runner")
	if !errors.Is(err, runner.ErrNotFound) || !strings.Contains(err.Error(), "runner_list") {
		t.Fatalf("missing runner err = %v", err)
	}

	// Manager.ResolveForBot resolves both local and remote Bot defaults.
	if _, err := q.CreateBot(ctx, sqlc.CreateBotParams{ID: "local-bot", Name: "Local Bot", ThinkingLevel: "off", RunnerID: "", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateBot(ctx, sqlc.CreateBotParams{ID: "remote-bot", Name: "Remote Bot", ThinkingLevel: "off", RunnerID: legacyUUID, CreatedAt: 2}); err != nil {
		t.Fatal(err)
	}
	mgr := runner.NewManager(runner.ManagerConfig{DataDir: t.TempDir(), Queries: q})
	t.Cleanup(func() { _ = mgr.Close(ctx) })

	localDef, err := mgr.ResolveForBot(ctx, "local-bot", "")
	if err != nil || localDef.ID != runner.LocalID || localDef.Name != runner.LocalID {
		t.Fatalf("ResolveForBot(local-bot) = %+v, %v", localDef, err)
	}
	remoteDef, err := mgr.ResolveForBot(ctx, "remote-bot", "")
	if err != nil || remoteDef.ID != legacyUUID || remoteDef.Name != "Prod Linux" {
		t.Fatalf("ResolveForBot(remote-bot) = %+v, %v", remoteDef, err)
	}
}

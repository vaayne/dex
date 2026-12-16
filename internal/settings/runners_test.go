package settings

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner"
	"github.com/recally-io/dex/internal/vault/vaulttest"
)

func TestRunnerSlugIDsAndProviderResolution(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dataDir := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(dataDir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)
	mgr := runner.NewManager(runner.ManagerConfig{DataDir: dataDir, Queries: q})
	t.Cleanup(func() { _ = mgr.Close(ctx) })
	bots, err := engine.New(engine.Config{DataDir: dataDir, Vault: vaulttest.New(t, dataDir), Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bots.Close(context.WithoutCancel(ctx)) })
	svc := New(q, bots.Catalog, bots, mgr)

	// Custom slug, duplicate conflict, invalid format, and reserved words.
	custom, err := svc.CreateRunner(ctx, RunnerInput{ID: "prod-mac", Name: "Prod Mac", Kind: string(runner.KindRunner)})
	if err != nil || custom.ID != "prod-mac" {
		t.Fatalf("custom = %+v, %v", custom, err)
	}
	if _, err := svc.CreateRunner(ctx, RunnerInput{ID: "prod-mac", Name: "Dup", Kind: string(runner.KindRunner)}); !errors.Is(err, ErrConflict) {
		t.Fatalf("dup ID err = %v", err)
	}
	for _, bad := range []RunnerInput{
		{ID: "Bad_ID", Name: "Valid", Kind: string(runner.KindRunner)},
		{ID: "local", Name: "Valid", Kind: string(runner.KindRunner)},
		{Name: "LOCAL", Kind: string(runner.KindRunner)},
	} {
		if _, err := svc.CreateRunner(ctx, bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("bad input %+v err = %v", bad, err)
		}
	}

	// Auto-slugify with collision suffix and non-ASCII fallback.
	r1, err := svc.CreateRunner(ctx, RunnerInput{Name: "Build Server #1!", Kind: string(runner.KindRunner)})
	r2, err2 := svc.CreateRunner(ctx, RunnerInput{Name: "Build Server #1!", Kind: string(runner.KindRunner)})
	r3, err3 := svc.CreateRunner(ctx, RunnerInput{Name: "我的开发机", Kind: string(runner.KindRunner)})
	if err != nil || err2 != nil || err3 != nil || r1.ID != "build-server-1" || r2.ID != "build-server-1-2" || !regexp.MustCompile(`^r-[0-9a-f]{8}$`).MatchString(r3.ID) {
		t.Fatalf("auto slugs = (%q,%v) (%q,%v) (%q,%v)", r1.ID, err, r2.ID, err2, r3.ID, err3)
	}

	// Runner ID is immutable on update.
	if _, _, err := svc.UpdateRunner(ctx, custom.ID, RunnerInput{ID: "other-id", Name: "Prod Mac", Kind: string(runner.KindRunner)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("immutable ID err = %v", err)
	}

	// CLI provider resolves Runner by unique name and normalizes to canonical ID.
	saved, err := svc.SetProvider(ctx, Provider{ID: "remote-cli", API: "oar", Command: "oar", Args: "demo", RunnerID: " prod mac ", Models: []string{"m1"}})
	if err != nil || saved.RunnerID != custom.ID {
		t.Fatalf("SetProvider by name = %+v, %v", saved, err)
	}

	// A referenced Runner cannot be removed or changed for an OAR provider.
	p := Provider{ID: "remote-oar", API: "oar", Args: "demo", RunnerID: r1.ID, Models: []string{"m1"}}
	if _, err := svc.SetProvider(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteRunner(ctx, r1.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete OAR Runner: %v", err)
	}
	p.RunnerID = r2.ID
	if _, err := svc.SetProvider(ctx, p); !errors.Is(err, ErrConflict) {
		t.Fatalf("change OAR Runner: %v", err)
	}
}

package settings

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"sync/atomic"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/vault/vaulttest"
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
	svc := New(conn, bots.Catalog, bots, mgr)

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

func TestUserCannotReuseSandboxCredentialsAcrossBackends(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	data := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(data, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)
	var outbound atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		outbound.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	manager := runner.NewManager(runner.ManagerConfig{DataDir: data, Queries: q, E2BAPIURL: server.URL})
	t.Cleanup(func() { _ = manager.Close(ctx) })
	service := New(conn, nil, nil, manager)
	beamConfig := `{"backend":"beam","template":"stub-synthetic"}`
	e2bConfig := `{"apiUrl":"` + server.URL + `"}`
	for _, config := range []struct{ id, secret, raw string }{
		{"sample-beam", "synthetic-beam-token", beamConfig},
		{"sample-e2b", "synthetic-e2b-key", e2bConfig},
	} {
		if _, err := service.CreateRunner(ctx, RunnerInput{
			ID: config.id, Name: config.id, Secret: config.secret, Kind: "e2b", Config: []byte(config.raw),
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ id, config string }{
		{"sample-beam", e2bConfig},
		{"sample-beam", `{"backend":"e2b"}`},
		{"sample-beam", `{"backend":"beam","template":"different-stub"}`},
		{"sample-beam", `{"backend":"unknown"}`},
		{"sample-e2b", beamConfig},
	} {
		input := RunnerInput{Name: tc.id, Kind: "e2b", Config: []byte(tc.config)}
		before, err := q.GetRunner(ctx, tc.id)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := service.UpdateRunner(ctx, tc.id, input); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted a conflicting Sandbox edit for %s: %v", tc.id, err)
		}
		if _, err := service.ProbeRunner(ctx, tc.id, input); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted a conflicting Sandbox probe for %s: %v", tc.id, err)
		}
		after, err := q.GetRunner(ctx, tc.id)
		if err != nil || after != before {
			t.Fatalf("conflicting edit changed %s: %v", tc.id, err)
		}
	}
	for _, tc := range []struct{ id, config string }{
		{"sample-beam", beamConfig},
		{"sample-e2b", `{"template":"new-template","apiUrl":"` + server.URL + `"}`},
	} {
		input := RunnerInput{Name: tc.id, Kind: "e2b", Secret: "rotated-synthetic", Config: []byte(tc.config)}
		if _, _, err := service.UpdateRunner(ctx, tc.id, input); err != nil {
			t.Fatalf("same-backend rotation for %s: %v", tc.id, err)
		}
		after, err := q.GetRunner(ctx, tc.id)
		if err != nil || after.Secret != input.Secret {
			t.Fatalf("rotation did not save the new key for %s: %v", tc.id, err)
		}
	}
	if outbound.Load() != 0 {
		t.Fatal("a rejected probe contacted the gateway, or an update allocated a sandbox")
	}
}

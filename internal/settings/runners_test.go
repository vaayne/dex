package settings

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner"
	"github.com/recally-io/dex/internal/vault/vaulttest"
)

func newRunnerSettingsTest(t *testing.T) (*Service, *sqlc.Queries) {
	t.Helper()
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
	return New(q, bots.Catalog, bots, mgr), q
}

func TestUserCreatesRunnersWithShortSlugIDs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, q := newRunnerSettingsTest(t)

	// Custom short slug ID succeeds.
	custom, err := svc.CreateRunner(ctx, RunnerInput{ID: "prod-mac", Name: "Prod Mac", Kind: string(runner.KindRunner)})
	if err != nil || custom.ID != "prod-mac" || custom.Name != "Prod Mac" {
		t.Fatalf("create custom ID = %+v, %v", custom, err)
	}

	// Duplicate custom ID fails with ErrConflict.
	if _, err := svc.CreateRunner(ctx, RunnerInput{ID: "prod-mac", Name: "Another Mac", Kind: string(runner.KindRunner)}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate custom ID err = %v, want ErrConflict", err)
	}

	// Invalid custom ID formats fail with ErrInvalid.
	for _, badID := range []string{"Prod-Mac", "prod_mac", "-leading", "has space", strings.Repeat("a", 33), "中文"} {
		if _, err := svc.CreateRunner(ctx, RunnerInput{ID: badID, Name: "Valid Name", Kind: string(runner.KindRunner)}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("bad ID %q err = %v, want ErrInvalid", badID, err)
		}
	}

	// Reserved custom IDs fail with ErrInvalid.
	for _, reserved := range []string{"local", "probe", "ssh-config", "default", "new", "all"} {
		if _, err := svc.CreateRunner(ctx, RunnerInput{ID: reserved, Name: "Valid Name", Kind: string(runner.KindRunner)}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("reserved ID %q err = %v, want ErrInvalid", reserved, err)
		}
	}

	// Name "local" (case-insensitive) is rejected on create and update.
	for _, localName := range []string{"local", "Local", " LOCAL "} {
		if _, err := svc.CreateRunner(ctx, RunnerInput{Name: localName, Kind: string(runner.KindRunner)}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("create name %q err = %v, want ErrInvalid", localName, err)
		}
		if _, _, err := svc.UpdateRunner(ctx, custom.ID, RunnerInput{Name: localName, Kind: string(runner.KindRunner)}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("update name %q err = %v, want ErrInvalid", localName, err)
		}
	}

	// Auto-slugify from ASCII name, with -2 / -3 collision suffixes.
	first, err := svc.CreateRunner(ctx, RunnerInput{Name: "Build Server #1!", Kind: string(runner.KindRunner)})
	if err != nil || first.ID != "build-server-1" {
		t.Fatalf("auto slug 1 = %+v, %v", first, err)
	}
	second, err := svc.CreateRunner(ctx, RunnerInput{Name: "Build Server #1!", Kind: string(runner.KindRunner)})
	if err != nil || second.ID != "build-server-1-2" {
		t.Fatalf("auto slug 2 = %+v, %v", second, err)
	}
	third, err := svc.CreateRunner(ctx, RunnerInput{Name: "Build Server #1!", Kind: string(runner.KindRunner)})
	if err != nil || third.ID != "build-server-1-3" {
		t.Fatalf("auto slug 3 = %+v, %v", third, err)
	}

	// Long 32-char slug truncates cleanly and suffix stays within 32 chars.
	longName := strings.Repeat("a", 40)
	long1, err := svc.CreateRunner(ctx, RunnerInput{Name: longName, Kind: string(runner.KindRunner)})
	if err != nil || len(long1.ID) != 32 || long1.ID != strings.Repeat("a", 32) {
		t.Fatalf("long slug 1 = %q, %v", long1.ID, err)
	}
	long2, err := svc.CreateRunner(ctx, RunnerInput{Name: longName, Kind: string(runner.KindRunner)})
	if err != nil || len(long2.ID) != 32 || long2.ID != strings.Repeat("a", 30)+"-2" {
		t.Fatalf("long slug 2 = %q, %v", long2.ID, err)
	}

	// Pure non-ASCII name and reserved-slug names fall back to short random r-<8hex> IDs.
	randomPattern := regexp.MustCompile(`^r-[0-9a-f]{8}$`)
	for _, name := range []string{"我的开发机", "Probe", "SSH Config", "Default"} {
		r, err := svc.CreateRunner(ctx, RunnerInput{Name: name, Kind: string(runner.KindRunner)})
		if err != nil || !randomPattern.MatchString(r.ID) {
			t.Fatalf("fallback ID for %q = %q, %v", name, r.ID, err)
		}
	}

	// Legacy UUID Runner stays immutable and editable without changing its ID.
	const legacyUUID = "01a1fd71-fd87-707f-8611-e203e595c4ba"
	if _, err := q.CreateRunner(ctx, sqlc.CreateRunnerParams{
		ID: legacyUUID, Name: "Legacy Box", Kind: string(runner.KindRunner), Config: "{}", CreatedAt: 1, UpdatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	updated, _, err := svc.UpdateRunner(ctx, legacyUUID, RunnerInput{Name: "Legacy Renamed", Kind: string(runner.KindRunner)})
	if err != nil || updated.ID != legacyUUID || updated.Name != "Legacy Renamed" {
		t.Fatalf("update legacy UUID = %+v, %v", updated, err)
	}
	// Passing the same ID on update is allowed; passing a different ID is rejected.
	if _, _, err := svc.UpdateRunner(ctx, legacyUUID, RunnerInput{ID: legacyUUID, Name: "Legacy Still", Kind: string(runner.KindRunner)}); err != nil {
		t.Fatalf("update with same ID: %v", err)
	}
	if _, _, err := svc.UpdateRunner(ctx, legacyUUID, RunnerInput{ID: "new-slug", Name: "Legacy Still", Kind: string(runner.KindRunner)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("update changing ID err = %v, want ErrInvalid", err)
	}
}

func TestUserResolvesACPRunnerByNameAndNormalizesToID(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, _ := newRunnerSettingsTest(t)

	// Given an Outbound Machine, an SSH Machine, and two duplicate-named Outbound Machines.
	outbound, err := svc.CreateRunner(ctx, RunnerInput{ID: "mac-studio", Name: "Mac Studio", Kind: string(runner.KindRunner)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateRunner(ctx, RunnerInput{ID: "ssh-box", Name: "SSH Box", Kind: string(runner.KindSSH), Config: []byte(`{"host":"ssh.example.test"}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateRunner(ctx, RunnerInput{ID: "dup-1", Name: "Shared Runner", Kind: string(runner.KindRunner)}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateRunner(ctx, RunnerInput{ID: "dup-2", Name: "shared runner", Kind: string(runner.KindRunner)}); err != nil {
		t.Fatal(err)
	}

	// Saving an ACP provider with unique Runner name normalizes and stores the canonical ID.
	saved, err := svc.SetProvider(ctx, Provider{
		ID: "remote-cli", API: "acp", Command: "agy", RunnerID: "  mac studio ", Models: []string{"m1"},
	})
	if err != nil || saved.RunnerID != outbound.ID {
		t.Fatalf("SetProvider by name = %+v, %v; want runnerId=%q", saved, err, outbound.ID)
	}

	// "LOCAL" (case-insensitive) normalizes to empty stored RunnerID (built-in local).
	localSaved, err := svc.SetProvider(ctx, Provider{
		ID: "local-cli", API: "acp", Command: "agy", RunnerID: " LOCAL ", Models: []string{"m1"},
	})
	if err != nil || localSaved.RunnerID != "" {
		t.Fatalf("SetProvider with LOCAL = %+v, %v; want empty runnerId", localSaved, err)
	}

	// Non-outbound Runner (SSH) fails with ErrInvalid even when referenced by name.
	if _, err := svc.SetProvider(ctx, Provider{
		ID: "bad-kind", API: "acp", Command: "agy", RunnerID: "SSH Box", Models: []string{"m1"},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("SSH runner ACP err = %v, want ErrInvalid", err)
	}

	// Ambiguous name and missing Runner fail with ErrInvalid and clear messages.
	if _, err := svc.SetProvider(ctx, Provider{
		ID: "ambig-cli", API: "acp", Command: "agy", RunnerID: "Shared Runner", Models: []string{"m1"},
	}); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "dup-1") || !strings.Contains(err.Error(), "dup-2") {
		t.Fatalf("ambiguous ACP err = %v", err)
	}
	if _, err := svc.SetProvider(ctx, Provider{
		ID: "missing-cli", API: "acp", Command: "agy", RunnerID: "no-such-runner", Models: []string{"m1"},
	}); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "runner_list") {
		t.Fatalf("missing ACP err = %v", err)
	}
}

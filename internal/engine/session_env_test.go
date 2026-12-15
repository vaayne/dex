package engine

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/runner"
)

type countingRunnerProvider struct {
	mgr   *runner.Manager
	local runner.Provider
	opens atomic.Int32
	gate  chan struct{}
	enter chan struct{}
	once  sync.Once
}

func (p *countingRunnerProvider) Resolve(ctx context.Context, ref string) (runner.Resolved, error) {
	return p.mgr.Resolve(ctx, ref)
}

func (p *countingRunnerProvider) ResolveForBot(ctx context.Context, botID, ref string) (runner.Resolved, error) {
	return p.mgr.ResolveForBot(ctx, botID, ref)
}

func (p *countingRunnerProvider) Stamp(ctx context.Context, _, runnerID string) (string, error) {
	if runnerID == "" {
		return "bot-default", nil
	}
	res, err := p.mgr.Resolve(ctx, runnerID)
	if err != nil {
		return "", err
	}
	return "stamp:" + res.ID, nil
}

func (p *countingRunnerProvider) Open(ctx context.Context, botID, runnerID string) (runner.Handle, error) {
	if p.gate != nil && runnerID != "" {
		p.once.Do(func() {
			if p.enter != nil {
				close(p.enter)
			}
		})
		select {
		case <-p.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	p.opens.Add(1)
	h, err := p.local.Open(ctx, botID, runner.LocalID)
	if err != nil {
		return nil, err
	}
	stamp, err := p.Stamp(ctx, botID, runnerID)
	if err != nil {
		_ = h.Close(ctx)
		return nil, err
	}
	return fixedStampHandle{Handle: h, stamp: stamp}, nil
}

func (p *countingRunnerProvider) Close(ctx context.Context) error {
	return p.mgr.Close(ctx)
}

type fixedStampHandle struct {
	runner.Handle
	stamp string
}

func (h fixedStampHandle) Stamp() string { return h.stamp }

func TestUserLeaseNormalizesIDAndNameToSingleEntry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dataDir := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(dataDir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)

	// Given a saved Runner whose canonical ID differs from its display name.
	if _, err := q.CreateRunner(ctx, sqlc.CreateRunnerParams{
		ID: "dev-box", Name: "Dev Box", Kind: string(runner.KindSSH), Config: `{"host":"dev"}`, CreatedAt: 1, UpdatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	mgr := runner.NewManager(runner.ManagerConfig{DataDir: dataDir, Queries: q})
	provider := &countingRunnerProvider{
		mgr:   mgr,
		local: runner.NewLocalProvider(dataDir, t.TempDir()),
		gate:  make(chan struct{}),
		enter: make(chan struct{}),
	}
	t.Cleanup(func() { _ = provider.Close(ctx) })
	envs := &environments{botID: "default", provider: provider, files: &botExtensions{botID: "default"}}
	t.Cleanup(func() { _ = envs.close(ctx) })

	// When two concurrent callers open the same Runner by ID and by Name, they share one in-flight open and one lease.
	var (
		wg             sync.WaitGroup
		envByID        sessionEnv
		envByName      sessionEnv
		errID, errName error
	)
	wg.Go(func() {
		envByID, errID = envs.byID(ctx, "dev-box")
	})
	<-provider.enter
	wg.Go(func() {
		envByName, errName = envs.byID(ctx, "  Dev Box ")
	})
	close(provider.gate)
	wg.Wait()
	if errID != nil || errName != nil {
		t.Fatalf("concurrent byID errID=%v errName=%v", errID, errName)
	}
	if envByID.ID != "dev-box" || envByName.ID != "dev-box" {
		t.Fatalf("canonical lease IDs: byID=%q byName=%q", envByID.ID, envByName.ID)
	}
	if envByID.Handle != envByName.Handle {
		t.Fatal("ID and Name calls did not share the same Handle")
	}
	if got := provider.opens.Load(); got != 1 {
		t.Fatalf("provider.Open called %d times, want 1", got)
	}

	// Sequential call with different casing reuses the same canonical lease.
	envAgain, err := envs.byID(ctx, "DEV BOX")
	if err != nil {
		t.Fatal(err)
	}
	if envAgain.ID != "dev-box" || envAgain.Handle != envByID.Handle || provider.opens.Load() != 1 {
		t.Fatalf("reused lease mismatch: id=%q opens=%d", envAgain.ID, provider.opens.Load())
	}

	// "LOCAL" and "local" also normalize to one lease key.
	localUpper, err := envs.byID(ctx, "LOCAL")
	if err != nil {
		t.Fatal(err)
	}
	localLower, err := envs.byID(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	if localUpper.ID != runner.LocalID || localLower.ID != runner.LocalID || localUpper.Handle != localLower.Handle {
		t.Fatalf("local lease mismatch: upper=%q lower=%q", localUpper.ID, localLower.ID)
	}
	if got := provider.opens.Load(); got != 2 {
		t.Fatalf("provider.Open called %d times total, want 2 (dev-box + local)", got)
	}
	envs.mu.Lock()
	leaseCount := len(envs.leases)
	_, hasCanonical := envs.leases["dev-box"]
	_, hasNameKey := envs.leases["Dev Box"]
	envs.mu.Unlock()
	if leaseCount != 2 || !hasCanonical || hasNameKey {
		t.Fatalf("unexpected lease map state: count=%d hasCanonical=%v hasNameKey=%v", leaseCount, hasCanonical, hasNameKey)
	}
}

func TestUserRunnerPromptIncludesNameAndIDWithoutDuplication(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dataDir := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(dataDir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)

	if _, err := q.CreateRunner(ctx, sqlc.CreateRunnerParams{
		ID: "prod-mac", Name: "Prod Mac", Kind: string(runner.KindRunner), Config: "{}", CreatedAt: 1, UpdatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateRunner(ctx, sqlc.CreateRunnerParams{
		ID: "macmini", Name: "macmini", Kind: string(runner.KindRunner), Config: "{}", CreatedAt: 2, UpdatedAt: 2,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateBot(ctx, sqlc.CreateBotParams{
		ID: "remote-bot", Name: "Remote Bot", ThinkingLevel: "off", RunnerID: "prod-mac", CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}

	// Unit cases for formatRunnerPrompt.
	for _, tc := range []struct {
		name, id, wantPrefix string
	}{
		{"Prod Mac", "prod-mac", "You work on Runner Prod Mac (prod-mac). "},
		{"local", "local", "You work on Runner local. "},
		{"macmini", "macmini", "You work on Runner macmini. "},
		{"", "01a1fd71-fd87-707f-8611-e203e595c4ba", "You work on Runner 01a1fd71-fd87-707f-8611-e203e595c4ba. "},
		{"", "", "You work on the Bot's default Runner. "},
	} {
		got := formatRunnerPrompt(tc.name, tc.id)
		if !strings.HasPrefix(got, tc.wantPrefix) {
			t.Fatalf("formatRunnerPrompt(%q, %q) = %q, want prefix %q", tc.name, tc.id, got, tc.wantPrefix)
		}
		if tc.name == tc.id && strings.Contains(got, "("+tc.id+")") {
			t.Fatalf("duplicate parenthetical for name==id: %q", got)
		}
	}

	// Integrated environments.currentRunner checks.
	mgr := runner.NewManager(runner.ManagerConfig{DataDir: dataDir, Queries: q})
	t.Cleanup(func() { _ = mgr.Close(ctx) })
	envs := &environments{botID: "remote-bot", provider: mgr}

	// Bot default remote runner shows "Prod Mac (prod-mac)".
	name, id := envs.currentRunner(ctx, 0)
	if got := formatRunnerPrompt(name, id); !strings.HasPrefix(got, "You work on Runner Prod Mac (prod-mac). ") {
		t.Fatalf("bot default remote prompt = %q", got)
	}

	// Explicit session selection with name == id omits duplicate parentheses.
	envs.selected = func(context.Context, Ref) (string, error) { return "macmini", nil }
	name, id = envs.currentRunner(ctx, 42)
	if got := formatRunnerPrompt(name, id); !strings.HasPrefix(got, "You work on Runner macmini. ") {
		t.Fatalf("name==id prompt = %q", got)
	}

	// ACP project runner resolves display name from DB.
	acpCtx := context.WithValue(ctx, acpToolProjectKey{}, AcpToolProject{RunnerID: "prod-mac", Cwd: "/repo"})
	name, id = envs.currentRunner(acpCtx, 42)
	if got := formatRunnerPrompt(name, id); !strings.HasPrefix(got, "You work on Runner Prod Mac (prod-mac). ") {
		t.Fatalf("ACP remote prompt = %q", got)
	}

	// ACP local runner avoids duplicate "(local)".
	acpLocalCtx := context.WithValue(ctx, acpToolProjectKey{}, AcpToolProject{RunnerID: runner.LocalID, Cwd: "/repo"})
	name, id = envs.currentRunner(acpLocalCtx, 42)
	if got := formatRunnerPrompt(name, id); !strings.HasPrefix(got, "You work on Runner local. ") {
		t.Fatalf("ACP local prompt = %q", got)
	}
}

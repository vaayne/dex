package engine

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/dexoar"
	"github.com/vaayne/dex/internal/runner"
)

type identityStatusProvider struct {
	runner.Provider
	mu      sync.Mutex
	offline map[string]bool
	seen    map[string]string
}

func (p *identityStatusProvider) record(runnerID, botID string) {
	p.mu.Lock()
	p.seen[runnerID] = botID
	p.mu.Unlock()
}

func (p *identityStatusProvider) Open(ctx context.Context, botID, runnerID string) (runner.Handle, error) {
	p.record(runnerID, botID)
	return p.Provider.Open(ctx, botID, runner.LocalID)
}

func (p *identityStatusProvider) Stamp(ctx context.Context, botID, runnerID string) (string, error) {
	p.record(runnerID, botID)
	return p.Provider.Stamp(ctx, botID, runner.LocalID)
}

func (p *identityStatusProvider) Status(_ context.Context, botID, runnerID string) string {
	p.record(runnerID, botID)
	p.mu.Lock()
	offline := p.offline[runnerID]
	p.mu.Unlock()
	if offline {
		return "offline"
	}
	return "available"
}

func (p *identityStatusProvider) lastBot(runnerID string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seen[runnerID]
}

type identityScenario struct {
	name       string
	ref        Ref
	owner      string
	profile    string
	runtimeKey string
}

type identityFixture struct {
	a       *Bots
	conn    *sql.DB
	q       *sqlc.Queries
	data    string
	status  *identityStatusProvider
	scenes  map[string]identityScenario
	session map[string]int64
}

const identityS2Runtime = "0123456789abcdef0123456789abcdef"

func newIdentityFixture(t *testing.T) *identityFixture {
	t.Helper()
	ctx := t.Context()
	data := t.TempDir()
	conn := testControlDB(t, data)
	q := sqlc.New(conn)
	for _, id := range []string{"coordinator", "source", "botx"} {
		if err := q.CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{ID: id, Name: id, CreatedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	createProject := func(id, name string, hash byte) int64 {
		t.Helper()
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		tq := q.WithTx(tx)
		main, err := tq.CreateProjectMain(ctx, sqlc.CreateProjectMainParams{
			ProjectID: sql.NullString{String: id, Valid: true}, CreatedAt: 1,
		})
		if err != nil {
			t.Fatalf("main %s: %v", id, err)
		}
		if _, err := tq.CreateProject(ctx, sqlc.CreateProjectParams{
			ID: id, Name: name, MainSessionID: main, CreationHash: []byte{hash}, Now: 1,
		}); err != nil {
			t.Fatalf("project %s: %v", id, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit project %s: %v", id, err)
		}
		return main
	}
	p1 := createProject("p1", "Project One", 1)
	p2 := createProject("p2", "Project Two", 2)
	p3 := createProject("p3", "Project Three", 3)
	for _, stmt := range []string{
		`INSERT INTO project_storage(storage_key, project_id) VALUES ('source', 'p1')`,
		fmt.Sprintf(`INSERT INTO session_storage(session_id, storage_key, project_id) VALUES (%d, 'source', 'p1')`, p1),
		fmt.Sprintf(`INSERT INTO project_runtimes(runtime_key, storage_key, project_id) VALUES ('%s', 'source', 'p2')`, identityS2Runtime),
		fmt.Sprintf(`INSERT INTO session_storage(session_id, storage_key, project_id) VALUES (%d, 'source', 'p2')`, p2),
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	local := runner.NewLocalProvider(data, "")
	provider := &identityStatusProvider{Provider: local, offline: map[string]bool{}, seen: map[string]string{}}
	a := coreEngine(t, Config{
		DataDir:            data,
		Home:               t.TempDir(),
		BaseEnv:            map[string]string{"PATH": os.Getenv("PATH")},
		ControlDB:          conn,
		RuntimeStorage:     q.RuntimeStorage,
		CoordinatorStorage: q.CoordinatorStorage,
		BotExists:          q.ExecutionProfileExists,
		ExecEnv:            provider,
	})
	create := func(bot string, sessionID int64) Ref {
		t.Helper()
		ref, err := a.Create(ctx, bot, Options{
			SessionID: sessionID,
			CLI:       true,
			Model:     ModelRef{Provider: "faux", ModelID: "echo"},
		})
		if err != nil {
			t.Fatalf("create %s session %d: %v", bot, sessionID, err)
		}
		if sessionID != 0 {
			if _, err := conn.ExecContext(ctx, `UPDATE sessions SET execution_id = ? WHERE id = ?`, ref.ID, sessionID); err != nil {
				t.Fatalf("bind execution %s: %v", bot, err)
			}
		}
		return ref
	}
	s1 := create("coordinator", p1)
	s2 := create("coordinator", p2)
	s3 := create("coordinator", p3)
	s4 := create("botx", 0)
	f := &identityFixture{
		a: a, conn: conn, q: q, data: data, status: provider,
		session: map[string]int64{"p1": p1, "p2": p2, "p3": p3},
		scenes: map[string]identityScenario{
			"s1": {name: "s1", ref: s1, owner: "coordinator", profile: "source", runtimeKey: "source"},
			"s2": {name: "s2", ref: s2, owner: "coordinator", profile: "source", runtimeKey: identityS2Runtime},
			"s3": {name: "s3", ref: s3, owner: "coordinator", profile: "coordinator", runtimeKey: "coordinator"},
			"s4": {name: "s4", ref: s4, owner: "botx", profile: "botx", runtimeKey: "botx"},
		},
	}
	return f
}

func (f *identityFixture) businessRef(s identityScenario) Ref {
	return Ref{BotID: s.owner, ID: s.ref.ID}
}

func (f *identityFixture) profileRef(s identityScenario) Ref {
	return Ref{BotID: s.profile, ID: s.ref.ID}
}

func TestIdentityResolutionSeparatesBusinessRuntimeAndProfile(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newIdentityFixture(t)
	for _, name := range []string{"s1", "s2", "s3", "s4"} {
		t.Run(name, func(t *testing.T) {
			s := f.scenes[name]
			id, err := f.a.resolveBusinessIdentity(ctx, f.businessRef(s))
			if err != nil {
				t.Fatalf("resolveBusinessIdentity: %v", err)
			}
			if id.ownerRef != f.businessRef(s) || id.runtimeKey != s.runtimeKey || id.profile != s.profile {
				t.Fatalf("business identity = %+v, want owner=%+v runtimeKey=%q profile=%q", id, f.businessRef(s), s.runtimeKey, s.profile)
			}
			profileID, err := f.a.resolveProfileIdentity(ctx, f.profileRef(s))
			if err != nil {
				t.Fatalf("resolveProfileIdentity: %v", err)
			}
			if profileID.ownerRef != f.businessRef(s) || profileID.runtimeKey != s.runtimeKey || profileID.profile != s.profile {
				t.Fatalf("profile identity = %+v", profileID)
			}
			if profile, err := f.a.resolveStorage(ctx, s.runtimeKey); err != nil || profile != s.profile {
				t.Fatalf("resolveStorage(%q) = (%q, %v), want %q", s.runtimeKey, profile, err, s.profile)
			}
			// A wrong public business BotID must still be rejected by checkRef.
			if _, err := f.a.resolveBusinessIdentity(ctx, Ref{BotID: "wrongbot", ID: s.ref.ID}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("wrong business BotID error = %v, want ErrNotFound", err)
			}
			// An internal callback cannot present the owner or another profile as the profile.
			wrongProfile := "wrongbot"
			if name == "s2" || name == "s1" {
				wrongProfile = "coordinator"
			}
			if _, err := f.a.resolveProfileIdentity(ctx, Ref{BotID: wrongProfile, ID: s.ref.ID}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("wrong profile %q error = %v, want ErrNotFound", wrongProfile, err)
			}
		})
	}
}

func TestDexOARBusinessEntryKeepsOwnerValidation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newIdentityFixture(t)
	s := f.scenes["s2"]
	wrong := f.profileRef(s) // a valid profile, but not the public business owner
	if _, err := f.a.InspectDexOAR(ctx, wrong); !errors.Is(err, ErrNotFound) {
		t.Fatalf("InspectDexOAR(wrong business) = %v, want ErrNotFound", err)
	}
	if _, err := f.a.StopDexOARTask(ctx, wrong, "task-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("StopDexOARTask(wrong business) = %v, want ErrNotFound", err)
	}
	if _, err := f.a.SteerDexOARInput(ctx, wrong, Input{Content: "steer"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SteerDexOARInput(wrong business) = %v, want ErrNotFound", err)
	}
	if _, err := f.a.CompactDexOAR(ctx, wrong, CLIBinding{}, "missing-provider"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CompactDexOAR(wrong business) = %v, want ErrNotFound", err)
	}
}

func TestRunDexOARProfileEntryUsesResolvedIdentity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newIdentityFixture(t)
	s := f.scenes["s2"]
	tr := newPoolFakeTransport()
	api := dexoar.NewAPI(tr)
	b := CLIBinding{Command: "codex", Runtime: "codex", Cwd: t.TempDir()}
	p := CLIPrompt{Request: CLIRequest{
		Ref: f.profileRef(s), Text: "hello", EntryKind: "dex.user",
		Target: &CLITarget{Model: ModelRef{Provider: "p", ModelID: "m"}},
	}}
	hooks := fixtureCLIHooks(&b)
	ans, failure := f.a.runDexOAR(ctx, api, "conn", b, p, CLIStream{}, hooks, poolTestCaps(), "")
	if failure != "" || ans != "ok" {
		t.Fatalf("runDexOAR = (%q, %q), want (\"ok\", \"\")", ans, failure)
	}
	pool := f.a.existingDexOARPool()
	if pool == nil {
		t.Fatal("missing dex-oar pool")
	}
	pool.mu.Lock()
	slot := pool.slots[f.businessRef(s)]
	handle := slot.handle
	pool.mu.Unlock()
	if handle == nil {
		t.Fatalf("pool slot not keyed by owner ref %+v", f.businessRef(s))
	}
	if handle.runtimeKey != s.runtimeKey || handle.profileBotID != s.profile {
		t.Fatalf("handle identity = (runtimeKey=%q profile=%q), want (%q, %q)", handle.runtimeKey, handle.profileBotID, s.runtimeKey, s.profile)
	}

	// The owner ref is not a valid profile callback: reject it before opening.
	beforeOpens, _, _ := tr.counts()
	wrong := CLIPrompt{Request: CLIRequest{
		Ref: f.businessRef(s), Text: "hello", EntryKind: "dex.user",
		Target: &CLITarget{Model: ModelRef{Provider: "p", ModelID: "m"}},
	}}
	if _, failure := f.a.runDexOAR(ctx, api, "conn", b, wrong, CLIStream{}, hooks, poolTestCaps(), ""); failure == "" {
		t.Fatal("runDexOAR accepted the owner ref as a profile")
	}
	if afterOpens, _, _ := tr.counts(); afterOpens != beforeOpens {
		t.Fatalf("wrong profile opened %d external sessions", afterOpens-beforeOpens)
	}
}

func TestGrantCLIMCPRejectsWrongProfile(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newIdentityFixture(t)
	s := f.scenes["s2"]
	_, err := f.a.GrantCLIMCP(ctx, &CLIMCP{}, Input{Origin: "web"}, TaskContext{
		BotID: s.owner, ConversationID: s.ref.ID, SourceRequestID: "source",
	}, &CLIBinding{})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("GrantCLIMCP with business BotID as profile = %v, want ErrNotFound", err)
	}
}

func TestToolWorkspaceUsesRuntimeResourcesAndProfileDirectories(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newIdentityFixture(t)
	s := f.scenes["s2"]
	workspace := filepath.Join(f.data, "agents", s.profile, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "note.txt"), []byte("profile-note"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := f.a.ReadWorkspaceFile(ctx, TaskContext{BotID: s.profile, ConversationID: s.ref.ID}, "note.txt", 1024)
	if err != nil || string(data) != "profile-note" {
		t.Fatalf("ReadWorkspaceFile through profile = (%q, %v)", data, err)
	}
	if _, err := f.a.ReadWorkspaceFile(ctx, TaskContext{BotID: s.owner, ConversationID: s.ref.ID}, "note.txt", 1024); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ReadWorkspaceFile with owner as profile = %v, want ErrNotFound", err)
	}
	if err := f.a.StageAttachment(ctx, TaskContext{BotID: s.owner, ConversationID: s.ref.ID}, Attachment{Path: "note.txt"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("StageAttachment with owner as profile = %v, want ErrNotFound", err)
	}
}

func TestSessionContextKeepsZeroIDAndCachesConvertedRuntime(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newIdentityFixture(t)
	opts := Options{Model: ModelRef{Provider: "faux", ModelID: "echo"}}
	if _, err := f.a.SessionContext(ctx, Ref{BotID: "unowned-profile", ID: 0}, opts, nil); err != nil {
		t.Fatalf("SessionContext(ref.ID == 0) = %v, must not validate a conversation", err)
	}
	for _, name := range []string{"s1", "s2", "s3", "s4"} {
		t.Run(name, func(t *testing.T) {
			s := f.scenes[name]
			ref := f.businessRef(s)
			conv, err := f.a.conversation(ctx, ref)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conv.Commit(ctx, func(tx durable.Tx) (any, error) {
				return tx.AppendEntry(conv.ID(), durable.EntryDraft{Kind: "dex.user", Model: []ai.Message{ai.UserMessage{Content: ai.UserText("hello")}}})
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.a.SessionContext(ctx, ref, opts, nil); err != nil {
				t.Fatalf("SessionContext: %v", err)
			}
			cacheKey := Ref{BotID: s.runtimeKey, ID: s.ref.ID}
			f.a.mu.Lock()
			_, cached := f.a.usageCache[cacheKey]
			_, businessCached := f.a.usageCache[ref]
			f.a.mu.Unlock()
			if !cached || (businessCached && cacheKey != ref) {
				t.Fatalf("usageCache keys wrong: runtime=%v business=%v key=%+v", cached, businessCached, cacheKey)
			}
			f.a.clearBotUsageCacheLocked(s.runtimeKey)
			f.a.mu.Lock()
			_, stillCached := f.a.usageCache[cacheKey]
			f.a.mu.Unlock()
			if stillCached {
				t.Fatalf("clearBotUsageCacheLocked(%q) did not clear %+v", s.runtimeKey, cacheKey)
			}
			if _, err := f.a.SessionContext(ctx, Ref{BotID: "wrongbot", ID: s.ref.ID}, opts, nil); !errors.Is(err, ErrNotFound) {
				t.Fatalf("SessionContext(wrong business) = %v, want ErrNotFound", err)
			}
		})
	}
}

func TestRunnerOfflineAndPinCLITurnSeparateRuntimeAndProfile(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newIdentityFixture(t)
	f.status.mu.Lock()
	f.status.offline["remote-off"] = true
	f.status.mu.Unlock()
	for _, name := range []string{"s1", "s2", "s3", "s4"} {
		t.Run(name, func(t *testing.T) {
			s := f.scenes[name]
			business, profile := f.businessRef(s), f.profileRef(s)
			if !f.a.RunnerOffline(ctx, business, "remote-off") {
				t.Fatal("RunnerOffline(business) = false, want true")
			}
			if got := f.status.lastBot("remote-off"); got != s.profile {
				t.Fatalf("RunnerOffline status botID = %q, want profile %q", got, s.profile)
			}
			if !f.a.RunnerOffline(ctx, profile, "remote-off") {
				t.Fatal("RunnerOffline(profile) = false, want true")
			}
			if f.a.RunnerOffline(ctx, business, runner.LocalID) || f.a.RunnerOffline(ctx, business, "remote-on") {
				t.Fatal("RunnerOffline reported an online runner offline")
			}
			target := CLITarget{Model: ModelRef{Provider: "p", ModelID: "m"}, RunnerID: "remote-on"}
			pin, err := f.a.PinCLITurn(ctx, runner.LocalID, profile, 77, target)
			if err != nil {
				t.Fatalf("PinCLITurn: %v", err)
			}
			wantPrefix := filepath.Join(f.data, "agents", s.profile, "cli-sessions", "77")
			if !strings.HasPrefix(pin.Cwd, wantPrefix) {
				t.Fatalf("PinCLITurn Cwd = %q, want prefix %q", pin.Cwd, wantPrefix)
			}
			if s.runtimeKey != s.profile && strings.Contains(pin.Cwd, s.runtimeKey) {
				t.Fatalf("PinCLITurn Cwd %q leaked runtimeKey %q as profile", pin.Cwd, s.runtimeKey)
			}
			if !pin.workdir.Remote || pin.workdir.RunnerID != "remote-on" ||
				pin.workdir.Cwd != filepath.Join(f.data, "agents", s.profile, "workspace") {
				t.Fatalf("PinCLITurn workdir = %+v", pin.workdir)
			}
			if got := f.status.lastBot("remote-on"); got != s.profile {
				t.Fatalf("PinCLITurn workspace lookup botID = %q, want profile %q", got, s.profile)
			}
			local, err := f.a.PinCLITurn(ctx, runner.LocalID, profile, 77, CLITarget{Model: ModelRef{Provider: "p", ModelID: "m"}, RunnerID: runner.LocalID})
			if err != nil {
				t.Fatalf("local PinCLITurn: %v", err)
			}
			if local.Cwd != filepath.Join(f.data, "agents", s.profile, "workspace") {
				t.Fatalf("local PinCLITurn Cwd = %q", local.Cwd)
			}
			if _, err := f.a.PinCLITurn(ctx, runner.LocalID, Ref{BotID: "wrongbot", ID: s.ref.ID}, 77, target); !errors.Is(err, ErrNotFound) {
				t.Fatalf("PinCLITurn(wrong profile) = %v, want ErrNotFound", err)
			}
		})
	}
}

func TestCompactDexOARColdHandleCarriesIdentity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newIdentityFixture(t)
	dir := t.TempDir()
	script := filepath.Join(dir, "identity-compact.mjs")
	if err := os.WriteFile(script, []byte(compactPoolScript), 0o600); err != nil {
		t.Fatal(err)
	}
	statsFile := filepath.Join(dir, "stats.json")
	ctrlFile := filepath.Join(dir, "ctrl.json")
	f.a.Catalog.SetDexOARConfig(dexoar.Config{
		ScriptPath: script,
		Env:        []string{"PATH=" + os.Getenv("PATH"), "STATS_FILE=" + statsFile, "CTRL_FILE=" + ctrlFile},
	})
	const providerID = "identity-dexoar"
	op, err := f.a.Catalog.ConfigureAsync(ctx, []ProviderSettings{{ID: providerID, API: "oar", Command: "dex-oar", Args: "supported", Models: []string{"m"}}})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(ctx); err != nil || len(failures) > 0 {
		t.Fatalf("configure failures=%v err=%v", failures, err)
	}
	pin, err := f.a.pinCLI(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pin.Command, pin.Runtime = "dex-oar", "supported"
	pin.ExternalID = "cold-s2-external"
	gate := filepath.Join(dir, "gate")
	writeCtrl := func(ctrl map[string]any) {
		t.Helper()
		raw, err := json.Marshal(ctrl)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ctrlFile, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeCtrl(map[string]any{"compactGate": gate})
	s := f.scenes["s2"]
	ref := f.businessRef(s)
	done := make(chan error, 1)
	go func() { _, err := f.a.CompactDexOAR(ctx, ref, pin, providerID); done <- err }()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for {
		if _, err := os.Stat(gate + ".started"); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("compact ended before gate: %v", err)
		case <-deadline.C:
			t.Fatal("compact did not reach gate")
		case <-time.After(10 * time.Millisecond):
		}
	}
	pool := f.a.existingDexOARPool()
	pool.mu.Lock()
	slot := pool.slots[ref]
	var handle *dexOARHandle
	if slot != nil {
		handle = slot.handle
	}
	pool.mu.Unlock()
	if handle == nil {
		t.Fatal("cold compact handle is missing")
	}
	if handle.runtimeKey != s.runtimeKey || handle.profileBotID != s.profile {
		t.Fatalf("cold compact handle = (runtimeKey=%q profile=%q), want (%q, %q)", handle.runtimeKey, handle.profileBotID, s.runtimeKey, s.profile)
	}
	if err := os.WriteFile(gate+".release", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("compact failed after release: %v", err)
	}
}

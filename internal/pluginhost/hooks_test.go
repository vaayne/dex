package pluginhost

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/event"
	"github.com/recally-io/dex/internal/task"
	"github.com/recally-io/dex/internal/vault/vaulttest"
	"github.com/recally-io/dex/internal/vmbudget"
)

// The tests in this file do not call t.Parallel, for the same reason as the poll tests.

const hookManifest = `{"apiVersion":1,"name":"%s","version":"%s","config":{"schema":{"type":"object"},"secrets":["token"]},
"fetch":{"origins":["%s"]},"trigger":{"webhook":{"maxBody":1024},"objects":["item"],"events":{}}%s}`

// auditScript checks the request. A Task change with "fail" in its content fails the Hook. The
// Hook tries dex.fetch on a declared origin and fails if the call reaches the network. It returns
// an Event, which Dex must ignore.
const auditScript = `globalThis.dexPlugin = {
  webhook() { return { response: { status: 204 }, events: [] }; },
  hooks: { async "task.changed"(r) {
    if (r.type !== "task.changed" || typeof r.entryId !== "number" || !/^T-\d+$/.test(r.task.key) ||
      typeof r.entry.content !== "string" || r.secrets !== undefined || r.config.team !== "ops") throw new Error("bad request");
    if (r.entry.content.includes("fail")) throw new Error("rejected " + r.entry.content);
    try { await dex.fetch({ url: "ORIGIN/page/1" }); } catch { return { events: [{ id: "hook", type: "x", objects: [{ type: "item", key: "1" }] }] }; }
    throw new Error("fetch ran");
  } },
};`

const stuckScript = `globalThis.dexPlugin = {
  webhook() { return { response: { status: 204 }, events: [] }; },
  hooks: { "task.changed"() { while (true) {} } },
};`

type hookHost struct {
	*Service
	t     *testing.T
	conn  *sql.DB
	tasks *task.Service
	feed  *feed
	clock time.Time
	key   string
}

// newHookHost starts a host with one Task. Its Hook calls retry after one minute of test time.
func newHookHost(t *testing.T) *hookHost {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := sqlc.New(conn).CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{ID: "default", Name: "Dex", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	tasks := task.New(conn, nil)
	s, err := New(conn, event.New(conn, tasks), vaulttest.Open(t, conn, dir), dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	h := &hookHost{Service: s, t: t, conn: conn, tasks: tasks, feed: newFeed(t), clock: time.UnixMilli(1_800_000_000_000)}
	s.now = func() time.Time { return h.clock }
	s.fetchClient = h.feed.srv.Client()
	s.hookRetry = time.Minute
	created, err := tasks.CreateTask(ctx, task.Owner, task.OriginUser, task.CreateTaskParams{AssigneeBotID: "default", Title: "Ship"})
	if err != nil {
		t.Fatal(err)
	}
	h.key = task.FormatKey(created.Number)
	return h
}

// installHook installs or updates a plugin. With enable, the Owner sets its config and enables it.
func (h *hookHost) installHook(name, version, script string, hooks, enable bool) {
	h.t.Helper()
	declared := ""
	if hooks {
		declared = `,"hooks":["task.changed"]`
	}
	manifest := fmt.Sprintf(hookManifest, name, version, h.feed.srv.URL, declared)
	(&pollHost{Service: h.Service, t: h.t}).install(manifest, strings.ReplaceAll(script, "ORIGIN", h.feed.srv.URL))
	if !enable {
		return
	}
	ctx := h.t.Context()
	if _, err := h.SetPluginConfig(ctx, api.SetPluginConfigRequestObject{Name: name, Body: &api.PluginConfig{"team": "ops"}}); err != nil {
		h.t.Fatal(err)
	}
	h.enable(name, true)
}

func (h *hookHost) enable(name string, on bool) {
	h.t.Helper()
	if _, err := h.SetPluginEnabled(h.t.Context(), api.SetPluginEnabledRequestObject{Name: name, Body: &api.SetPluginEnabledJSONRequestBody{Enabled: on}}); err != nil {
		h.t.Fatal(err)
	}
}

// note commits one Task change and returns its entry ID.
func (h *hookHost) note(content string) int64 {
	h.t.Helper()
	entry, err := h.tasks.PostEntry(h.t.Context(), task.Owner, task.OriginUser, h.key, task.PostEntryParams{Content: content}, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	return entry.ID
}

// state reads the Hook state that the Owner sees in Settings.
func (h *hookHost) state(name string) api.PluginHookState {
	h.t.Helper()
	out, err := h.ListPlugins(h.t.Context(), api.ListPluginsRequestObject{})
	if err != nil {
		h.t.Fatal(err)
	}
	for _, p := range out.(api.ListPlugins200JSONResponse).Installed {
		if p.Manifest.Name == name {
			if p.Hook == nil {
				h.t.Fatalf("plugin %s shows no Hook state", name)
			}
			return *p.Hook
		}
	}
	h.t.Fatalf("plugin %s is not installed", name)
	return api.PluginHookState{}
}

// later moves the test clock past each retry delay.
func (h *hookHost) later() { h.clock = h.clock.Add(time.Hour) }

func TestUserTaskChangedHookSeesItsOwnChangesInOrderAndSkipsAChangeAfterTenFailures(t *testing.T) {
	h := newHookHost(t)
	// Given Task history before the install, and a change while the plugin is disabled.
	h.note("fail: before the install")
	h.installHook("audit", "1", auditScript, true, false)
	h.note("fail: while disabled")

	// When the Owner enables the Hook and three Task changes commit, one of which fails.
	h.installHook("audit", "1", auditScript, true, true)
	one, two, three := h.note("one"), h.note("fail: two"), h.note("three")
	h.hookPass(t.Context())

	// Then the Hook gets only changes after the enable, in commit order, and the failed change
	// holds the later one.
	got := h.state("audit")
	if got.EntryId != one || got.Failures != 1 || !strings.Contains(got.LastError, fmt.Sprint(two)) || strings.Contains(got.LastError, "two") {
		t.Fatalf("after one pass: %+v; want delivered %d and one failure of %d without its content", got, one, two)
	}

	// When the change keeps failing.
	for range 8 {
		h.later()
		h.hookPass(t.Context())
	}
	if got := h.state("audit"); got.EntryId != one || got.Failures != 9 {
		t.Fatalf("after nine failures: %+v", got)
	}
	h.later()
	h.hookPass(t.Context())

	// Then the tenth failure skips it with a diagnostic, and the next change goes through.
	got = h.state("audit")
	if got.EntryId != three || got.Failures != 0 || !strings.Contains(got.LastError, fmt.Sprintf("Skipped Task change %d after 10 failed attempts", two)) {
		t.Fatalf("after the skip: %+v; want delivered %d", got, three)
	}
	// And the Hook has no network or Dex write path.
	if n := len(h.feed.seen()); n != 0 {
		t.Fatalf("a Hook reached the network %d times", n)
	}
	if n := (&pollHost{t: t, conn: h.conn}).count("SELECT count(*) FROM events"); n != 0 {
		t.Fatalf("a Hook result wrote %d Events", n)
	}
}

func TestUserFailingHookDoesNotBlockAnotherPlugin(t *testing.T) {
	h := newHookHost(t)
	// Given a Hook that never ends and a working Hook.
	h.installHook("stuck", "1", stuckScript, true, true)
	h.installHook("audit", "1", auditScript, true, true)
	start := h.state("stuck").EntryId
	h.note("one")
	last := h.note("two")

	// When Dex calls the Hooks.
	h.hookPass(t.Context())

	// Then the timeout counts as one failure of the stuck Hook, and the other Hook gets every change.
	if got := h.state("audit"); got.EntryId != last || got.Failures != 0 {
		t.Fatalf("the working Hook: %+v; want delivered %d", got, last)
	}
	if got := h.state("stuck"); got.EntryId != start || got.Failures != 1 || !strings.Contains(got.LastError, "timeout") {
		t.Fatalf("the stuck Hook: %+v", got)
	}
}

func TestUserHookWaitsWithoutAFailureWhenTheVMBudgetIsFull(t *testing.T) {
	h := newHookHost(t)
	h.installHook("audit", "1", auditScript, true, true)
	start := h.state("audit").EntryId
	last := h.note("one")

	// Given that all VM slots are in use.
	var releases []func()
	for range 4 {
		release, err := vmbudget.AcquireWorker()
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
	}
	h.hookPass(t.Context())

	// Then the Hook waits, and the wait is not a failure.
	if got := h.state("audit"); got.EntryId != start || got.Failures != 0 || got.LastError != "" {
		t.Fatalf("a full budget changed the Hook: %+v", got)
	}
	for _, release := range releases {
		release()
	}
	h.hookPass(t.Context())
	if got := h.state("audit"); got.EntryId != last {
		t.Fatalf("after a free slot: %+v; want delivered %d", got, last)
	}
}

func TestUserHookUpdateGetsNewAttemptsAndAnAddedHookStartsAtTheUpdate(t *testing.T) {
	h := newHookHost(t)
	// Given a failing Hook in its retry delay.
	h.installHook("stuck", "1", stuckScript, true, true)
	h.hookPass(t.Context())
	failing := h.note("one")
	h.hookPass(t.Context())
	if got := h.state("stuck"); got.Failures != 1 {
		t.Fatalf("want one failure: %+v", got)
	}

	// When the Owner updates the package with a working Hook.
	h.installHook("stuck", "2", auditScript, true, false)
	if _, err := h.SetPluginConfig(t.Context(), api.SetPluginConfigRequestObject{Name: "stuck", Body: &api.PluginConfig{"team": "ops"}}); err != nil {
		t.Fatal(err)
	}
	h.hookPass(t.Context())

	// Then the new code gets the same change at once, with new attempts.
	if got := h.state("stuck"); got.EntryId != failing || got.Failures != 0 || got.LastError != "" {
		t.Fatalf("after the update: %+v; want delivered %d", got, failing)
	}

	// Given an enabled plugin without a Hook, and a Task change that the new Hook would reject.
	h.installHook("later", "1", auditScript, false, true)
	h.note("fail: before the Hook")
	// When an update adds the Hook.
	h.installHook("later", "2", auditScript, true, false)
	h.hookPass(t.Context())
	// Then the Hook starts after the update.
	if got := h.state("later"); got.Failures != 0 || got.LastError != "" {
		t.Fatalf("an added Hook got an older change: %+v", got)
	}
	last := h.note("after")
	h.hookPass(t.Context())
	if got := h.state("later"); got.EntryId != last {
		t.Fatalf("an added Hook: %+v; want delivered %d", got, last)
	}
}

// gatedScript reports the config team of each Hook call to the test gate and then waits for it. It
// accepts a Task change only with the config team "ops".
const gatedScript = `globalThis.dexPlugin = {
  webhook() { return { response: { status: 204 }, events: [] }; },
  hooks: { async "task.changed"(r) {
    const team = r.config.team;
    await dex.fetch({ url: "GATE" + team });
    if (team !== "ops") throw new Error("wrong team");
  } },
};`

const hookGate = "https://hook-gate.invalid/"

// gateHooks replaces the VM host functions with a test sandbox. Its dex.fetch sends the team of each
// call to calls and returns only after the test sends to proceed. A Hook has no network access in
// Dex, so only this test sandbox answers. The VMs are the real compiler VMs.
func (h *hookHost) gateHooks() (calls <-chan string, proceed chan<- struct{}) {
	h.t.Helper()
	c, p := make(chan string), make(chan struct{})
	sandbox, err := newSandbox(h.t.TempDir(), func(ctx context.Context, _ []string, a fetchRequest) (fetchResponse, error) {
		select {
		case c <- strings.TrimPrefix(a.URL, hookGate):
		case <-ctx.Done():
			return fetchResponse{}, ctx.Err()
		}
		select {
		case <-p:
			return fetchResponse{Status: 204}, nil
		case <-ctx.Done():
			return fetchResponse{}, ctx.Err()
		}
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.sandbox.Close(); err != nil {
		h.t.Fatal(err)
	}
	h.sandbox = sandbox
	return c, p
}

// gatedCall returns the config team of the next Hook call that waits at the gate.
func (h *hookHost) gatedCall(calls <-chan string, done <-chan struct{}) string {
	h.t.Helper()
	select {
	case team := <-calls:
		return team
	case <-done:
		h.t.Fatal("the Hook pass ended without the expected call")
	case <-time.After(10 * time.Second):
		h.t.Fatal("no Hook call reached the gate")
	}
	return ""
}

// release lets the Hook call that waits at the gate continue.
func (h *hookHost) release(proceed chan<- struct{}) {
	h.t.Helper()
	select {
	case proceed <- struct{}{}:
	case <-time.After(10 * time.Second):
		h.t.Fatal("the Hook call ended before the gate let it continue")
	}
}

func TestUserHookGetsTheChangeAgainWhenTheOwnerChangesThePluginDuringACall(t *testing.T) {
	h := newHookHost(t)
	calls, proceed := h.gateHooks()
	h.installHook("audit", "1", strings.ReplaceAll(gatedScript, "GATE", hookGate), true, true)
	start := h.state("audit").EntryId
	h.note("one")

	// When the Owner changes the config while the Hook runs with the old config.
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.hookPass(t.Context())
	}()
	if team := h.gatedCall(calls, done); team != "ops" {
		t.Fatalf("the first Hook call has team %q; want the old config ops", team)
	}
	if _, err := h.SetPluginConfig(t.Context(), api.SetPluginConfigRequestObject{Name: "audit", Body: &api.PluginConfig{"team": "dev"}}); err != nil {
		t.Fatal(err)
	}
	h.release(proceed)

	// Then Dex discards the old result and calls the Hook again with the new config.
	if team := h.gatedCall(calls, done); team != "dev" {
		t.Fatalf("the Hook got the change again with team %q; want the new config dev", team)
	}
	h.release(proceed)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the Hook pass did not end")
	}
	if got := h.state("audit"); got.EntryId != start || got.Failures != 1 || !strings.Contains(got.LastError, "script") {
		t.Fatalf("the result of the old config was kept: %+v", got)
	}
}

func TestUserReenabledHookGetsTheChangesFromWhileItWasDisabledInOrder(t *testing.T) {
	h := newHookHost(t)
	// Given an enabled Hook that got one change, and a change that it did not get yet.
	h.installHook("audit", "1", auditScript, true, true)
	one := h.note("one")
	h.hookPass(t.Context())
	pending := h.note("fail: pending")

	// When the Owner disables the plugin and more Task changes commit.
	h.enable("audit", false)
	after := h.note("after")
	h.hookPass(t.Context())

	// Then a disabled Hook gets no call.
	if got := h.state("audit"); got.EntryId != one || got.Failures != 0 {
		t.Fatalf("a disabled Hook got a call: %+v", got)
	}

	// When the Owner enables the plugin again.
	h.enable("audit", true)
	h.hookPass(t.Context())

	// Then the Hook continues at the change after its saved place, not at the newest change.
	if got := h.state("audit"); got.EntryId != one || got.Failures != 1 || !strings.Contains(got.LastError, fmt.Sprint(pending)) {
		t.Fatalf("after the enable: %+v; want one failure of the pending change %d", got, pending)
	}
	for range 9 {
		h.later()
		h.hookPass(t.Context())
	}
	if got := h.state("audit"); got.EntryId != after {
		t.Fatalf("the changes from while the plugin was disabled: %+v; want delivered %d", got, after)
	}

	// When an update removes the Hook and a later update adds it again.
	h.installHook("audit", "2", auditScript, false, false)
	h.note("fail: without the Hook")
	h.installHook("audit", "3", auditScript, true, false)
	h.hookPass(t.Context())

	// Then the added Hook is a new Hook that starts at the update.
	if got := h.state("audit"); got.Failures != 0 || got.EntryId <= after {
		t.Fatalf("a Hook that an update added again got an older change: %+v", got)
	}
}

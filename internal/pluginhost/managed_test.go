package pluginhost

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/api"
)

const managedWebhook = `export default definePlugin({
  apiVersion: 2, name: "draft", version: "1",
  sources: { config: { schema: {}, secrets: [] }, webhook: { maxBody: 1024 } },
  handlers: { webhook() { return { response: { status: 200, body: "old" }, events: [] }; } },
});`

func TestUserReloadsManagedSourceAndKeepsLastGoodOnInvalidOrExpandedDraft(t *testing.T) {
	t.Parallel()
	h := newPollHost(t)
	ctx := t.Context()
	file := "draft.ts"
	h.must(nil, h.StartSources(ctx))
	start, err := h.WriteSourceFile(ctx, file, managedWebhook)
	if err != nil || start.Status != "active" || start.ActiveDigest == nil {
		t.Fatalf("write source: %+v, %v", start, err)
	}
	h.must(h.SetPluginModuleEnabled(ctx, api.SetPluginModuleEnabledRequestObject{
		Name: "draft", Module: "sources", Body: &api.PluginModuleEnableInput{Enabled: true, Digest: *start.ActiveDigest},
	}))
	result, err := h.CreateSource(ctx, api.CreateSourceRequestObject{Body: &api.CreateSourceInput{
		Plugin: "draft", BotId: "default", Name: "Draft", Enabled: true, Config: api.PluginConfig{},
	}})
	if err != nil {
		t.Fatal(err)
	}
	source := api.Source(result.(api.CreateSource201JSONResponse))
	deliver := func() string {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, *source.HookPath, nil)
		r.SetPathValue("id", source.Id)
		h.ServeWebhook(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("webhook: %d %q", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	if got := deliver(); got != "old" {
		t.Fatalf("initial response: %q", got)
	}
	current := strings.Replace(managedWebhook, `"old"`, `"next"`, 1)
	if err := os.WriteFile(filepath.Join(h.sourceDir, file), []byte(current), 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(15 * time.Second)
	for tick := time.Tick(10 * time.Millisecond); ; {
		select {
		case <-deadline:
			t.Fatal("the watched source did not reload")
		case <-tick:
			row, err := h.q.GetInstalledPlugin(ctx, "draft")
			if err == nil && row.Digest != *start.ActiveDigest {
				goto reloaded
			}
		}
	}

reloaded:
	if got := deliver(); got != "next" {
		t.Fatalf("reloaded webhook: %q", got)
	}
	bad, err := h.WriteSourceFile(ctx, file, "export default (")
	if err != nil || bad.Status != "error" || bad.Error == nil || bad.ActiveDigest == nil || deliver() != "next" {
		t.Fatalf("bad draft replaced the approved code: %+v, %v", bad, err)
	}
	expanded := strings.Replace(current, "secrets: []", `secrets: ["token"]`, 1)
	pending, err := h.WriteSourceFile(ctx, file, expanded)
	if err != nil || pending.Status != "pending" || pending.Candidate == nil || deliver() != "next" {
		t.Fatalf("expanded draft replaced the approved code: %+v, %v", pending, err)
	}
	approval := api.ApprovePluginDraftRequestObject{Name: "draft", Body: &api.ApprovePluginDraftJSONRequestBody{Digest: pending.Candidate.Digest}}
	expanded = strings.Replace(expanded, `"next"`, `"expanded"`, 1)
	h.must(h.WriteSourceFile(ctx, file, expanded))
	if _, err := h.ApprovePluginDraft(ctx, approval); !errors.Is(err, ErrConflict) {
		t.Fatalf("accepted stale approval: %v", err)
	}
	if got := deliver(); got != "next" {
		t.Fatalf("approval mismatch changed delivery: %q", got)
	}
	if err := os.Symlink(filepath.Join(h.sourceDir, file), filepath.Join(h.sourceDir, "copy.ts")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReadSourceFile(ctx, "copy.ts"); err == nil {
		t.Fatal("read a linked source")
	}
}

func TestUserKeepsAnInFlightPollPageAcrossAPermissionEquivalentReload(t *testing.T) {
	h := newPollHost(t)
	endpoint := h.feed.srv.URL
	const manifest = `{"apiVersion":2,"name":"feed","version":"2","sources":{
		"config":{"schema":{"type":"object"},"secrets":["token"]},
		"fetch":{"origins":["ORIGIN"]},"webhook":{"maxBody":1024},"poll":{"intervalSeconds":60}}}`
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.feed.set(1, `{"events":[`+item("old", "1")+`],"cursor":{"page":2},"again":true}`)
	h.feed.mu.Lock()
	h.feed.before = func(r *http.Request) {
		if r.URL.Path == "/page/1" {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
	}
	h.feed.mu.Unlock()
	go func() {
		defer close(done)
		h.PollDue(ctx)
	}()
	select {
	case <-time.After(15 * time.Second):
		t.Fatal("poll did not reach upstream")
	case <-started:
	}
	h.install(strings.Replace(manifest, "ORIGIN", endpoint, 1), feedScript)
	close(release)
	select {
	case <-time.After(15 * time.Second):
		t.Fatal("poll did not finish")
	case <-done:
	}
	if got := h.count("SELECT count(*) FROM events"); got != 1 {
		t.Fatalf("old page committed %d events", got)
	}
	state, err := h.q.GetSourceState(ctx, h.source.Id)
	if err != nil || state.Source.PollCursor.String != `{"page":2}` || len(h.feed.seen()) != 1 {
		t.Fatalf("old snapshot ran a second page or lost its cursor: %+v %v %v", state.Source.PollCursor, err, h.feed.seen())
	}
}

func TestUserConfirmsEachKindOfPermissionExpansion(t *testing.T) {
	t.Parallel()
	h := newPollHost(t)
	ctx := t.Context()
	h.must(nil, h.StartSources(ctx))
	const name = "permissions"
	const file = name + ".ts"
	const initial = `export default definePlugin({
  apiVersion: 2, name: "permissions", version: "1",
  tools: {
    config: { schema: {}, secrets: [] },
    fetch: [{ origin: "https://example.test", methods: ["GET"] }],
    definitions: [{ name: "read", description: "Read a record", parameters: { type: "object" }, approval: "always" }],
  },
  handlers: { tools: { read() { return { content: "ok" }; }, another() { return { content: "ok" }; } } },
});`
	start, err := h.WriteSourceFile(ctx, file, initial)
	if err != nil || start.Status != "active" || start.ActiveDigest == nil {
		t.Fatalf("initial status: %+v, %v", start, err)
	}
	for _, change := range []struct{ field, old, updated string }{
		{"origin", `"https://example.test"`, `"https://another.test"`},
		{"method", `["GET"]`, `["GET", "POST"]`},
		{"private network", `fetch: [`, `allowPrivateNetwork: true, fetch: [`},
		{"credentials", `secrets: []`, `secrets: ["TOKEN"]`},
		{"tool", `approval: "always" }]`, `approval: "always" }, { name: "another", description: "Another tool", parameters: { type: "object" } }]`},
		{"less approval", `, approval: "always"`, ""},
	} {
		candidate := strings.Replace(initial, change.old, change.updated, 1)
		state, err := h.WriteSourceFile(ctx, file, candidate)
		if err != nil || state.Status != "pending" || state.Candidate == nil || state.ActiveDigest == nil || *state.ActiveDigest != *start.ActiveDigest {
			t.Fatalf("%s expansion did not preserve the approved digest: %+v, %v", change.field, state, err)
		}
	}
	logged, err := h.WriteSourceFile(ctx, file, strings.Replace(initial, "secrets: []", `secrets: ["TOKEN"]`, 1))
	if err != nil || logged.Candidate == nil {
		t.Fatalf("write requested credential: %+v, %v", logged, err)
	}
	result, err := h.ApprovePluginDraft(ctx, api.ApprovePluginDraftRequestObject{
		Name: name, Body: &api.ApprovePluginDraftJSONRequestBody{Digest: logged.Candidate.Digest},
	})
	if err != nil {
		t.Fatal(err)
	}
	approved := api.PluginReloadStatus(result.(api.ApprovePluginDraft200JSONResponse))
	if approved.Status != "active" || approved.ActiveDigest == nil || *approved.ActiveDigest != logged.Candidate.Digest {
		t.Fatalf("Owner approval did not activate its candidate: %+v", approved)
	}
}

func TestUserApprovesPrivateHTTPForAPollModule(t *testing.T) {
	h := newPollHost(t)
	ctx := t.Context()
	requests := make(chan string, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Method + " " + r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"events":[]}`))
	}))
	defer upstream.Close()
	h.fetchClient = newFetchClient()
	h.must(nil, h.StartSources(ctx))
	code := strings.ReplaceAll(`export default definePlugin({
  apiVersion: 2, name: "feed", version: "2",
  sources: {
    config: { schema: { type: "object" }, secrets: ["token"] },
    poll: { intervalSeconds: 60 },
    allowPrivateNetwork: true, fetch: [{ origin: "ORIGIN", methods: ["POST"] }],
  },
  handlers: { async poll(req) {
    const response = await dex.fetch({url: "ORIGIN", method: "POST", credential: req.credentials.token});
    return JSON.parse(response.body);
  } },
});`, "ORIGIN", upstream.URL)
	pending, err := h.WriteSourceFile(ctx, "feed.ts", code)
	if err != nil || pending.Status != "pending" || pending.Candidate == nil {
		t.Fatalf("private HTTP draft must await approval: %+v, %v", pending, err)
	}
	digest := pending.Candidate.Digest
	h.must(h.ApprovePluginDraft(ctx, api.ApprovePluginDraftRequestObject{
		Name: "feed", Body: &api.ApprovePluginDraftJSONRequestBody{Digest: digest},
	}))
	h.must(h.SetPluginModuleEnabled(ctx, api.SetPluginModuleEnabledRequestObject{
		Name: "feed", Module: "sources", Body: &api.PluginModuleEnableInput{Enabled: true, Digest: digest},
	}))
	h.PollDue(ctx)
	select {
	case got := <-requests:
		if got != "POST Bearer synthetic-feed-token" {
			t.Fatalf("unexpected method or credential: %q", got)
		}
	default:
		t.Fatalf("the approved poll did not reach the private origin: %s", h.lastError())
	}
	if _, err := h.PreviewSource(ctx, api.PreviewSourceRequestObject{SourceId: h.source.Id}); err == nil || len(requests) != 0 {
		t.Fatal("preview ran a write method")
	}
}

func TestUserSeesPendingPermissionsAfterStartupScan(t *testing.T) {
	t.Parallel()
	h := newPollHost(t)
	ctx := t.Context()
	active, err := h.q.GetInstalledPlugin(ctx, "feed")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h.sourceDir, 0700); err != nil {
		t.Fatal(err)
	}
	source := strings.NewReplacer(`name: "draft"`, `name: "feed"`, "secrets: []", `secrets: ["extra"]`).Replace(managedWebhook)
	if err := os.WriteFile(filepath.Join(h.sourceDir, "feed.ts"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	h.must(nil, h.StartSources(ctx))
	response, err := h.ListPlugins(ctx, api.ListPluginsRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	list := response.(api.ListPlugins200JSONResponse)
	if len(list.Drafts) != 1 || list.Drafts[0].Status != "pending" || list.Drafts[0].Candidate == nil ||
		len(list.Installed) != 1 || list.Installed[0].Digest != active.Digest {
		t.Fatalf("expected the new credential to require approval and the old version to stay active: %+v", list)
	}
}

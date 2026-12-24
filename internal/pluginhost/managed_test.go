package pluginhost

import (
	"context"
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
  events: { config: { schema: {}, secrets: [] }, webhook: { maxBody: 1024 } },
  handlers: { webhook() { return { response: { status: 200, body: "old" }, events: [] }; } },
});`

func TestUserReloadsManagedSourceAndKeepsLastGoodOnInvalidDraft(t *testing.T) {
	t.Parallel()
	h := newPollHost(t)
	ctx := t.Context()
	file := "draft.ts"
	h.must(nil, h.StartSources(ctx))
	start, err := h.WriteSourceFile(ctx, file, managedWebhook)
	if err != nil || start.Status != "active" {
		t.Fatalf("write source: %+v, %v", start, err)
	}
	h.must(h.SetPluginEnabled(ctx, api.SetPluginEnabledRequestObject{
		Name: "draft", Body: &api.PluginEnableInput{Enabled: true},
	}))
	result, err := h.CreateEventSubscription(ctx, api.CreateEventSubscriptionRequestObject{Body: &api.CreateEventSubscriptionInput{
		Plugin: "draft", BotId: "default", Name: "Draft", Enabled: true, Config: api.PluginConfig{},
	}})
	if err != nil {
		t.Fatal(err)
	}
	source := api.EventSubscription(result.(api.CreateEventSubscription201JSONResponse))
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
	current := strings.NewReplacer(`"old"`, `"next"`, `version: "1"`, `version: "2"`).Replace(managedWebhook)
	if err := os.WriteFile(filepath.Join(h.sourceDir, file), []byte(current), 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(15 * time.Second)
	for tick := time.Tick(10 * time.Millisecond); ; {
		select {
		case <-deadline:
			t.Fatal("the watched source did not reload")
		case <-tick:
			catalog, err := h.Catalog(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, plugin := range catalog.Installed {
				if plugin.Manifest.Name == "draft" && plugin.Manifest.Version == "2" {
					goto reloaded
				}
			}
		}
	}

reloaded:
	if got := deliver(); got != "next" {
		t.Fatalf("reloaded webhook: %q", got)
	}
	bad, err := h.WriteSourceFile(ctx, file, "export default (")
	if err != nil || bad.Status != "error" || bad.Error == nil || deliver() != "next" {
		t.Fatalf("bad draft replaced the approved code: %+v, %v", bad, err)
	}
	if err := os.Symlink(filepath.Join(h.sourceDir, file), filepath.Join(h.sourceDir, "copy.ts")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReadSourceFile(ctx, "copy.ts"); err == nil {
		t.Fatal("read a linked source")
	}
}

func TestUserDiscardsAnInFlightPollPageAfterReload(t *testing.T) {
	h := newPollHost(t)
	endpoint := h.feed.srv.URL
	const manifest = `{"apiVersion":2,"name":"feed","version":"2","events":{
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
	if got := h.count("SELECT count(*) FROM events"); got != 0 {
		t.Fatalf("old page committed %d events", got)
	}
	state, err := h.q.GetEventSubscriptionState(ctx, h.source.Id)
	if err != nil || state.PollCursor.Valid || len(h.feed.seen()) != 1 {
		t.Fatalf("old snapshot ran a second page or advanced the cursor: %+v %v %v", state.PollCursor, err, h.feed.seen())
	}
}

func TestUserDeclaresPrivateHTTPForAPollModule(t *testing.T) {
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
  events: {
    config: { schema: { type: "object" }, secrets: ["token"] },
    poll: { intervalSeconds: 60 },
    allowPrivateNetwork: true, fetch: [{ origin: "ORIGIN", methods: ["POST"] }],
  },
  handlers: { async poll(req) {
    const response = await dex.fetch({url: "ORIGIN", method: "POST", credential: req.credentials.token});
    return JSON.parse(response.body);
  } },
});`, "ORIGIN", upstream.URL)
	status, err := h.WriteSourceFile(ctx, "feed/index.js", code)
	if err != nil || status.Status != "active" {
		t.Fatalf("private HTTP source was not active: %+v, %v", status, err)
	}
	h.PollDue(ctx)
	select {
	case got := <-requests:
		if got != "POST Bearer synthetic-feed-token" {
			t.Fatalf("unexpected method or credential: %q", got)
		}
	default:
		t.Fatalf("the approved poll did not reach the private origin: %s", h.lastError())
	}
	if _, err := h.PreviewEventSubscription(ctx, api.PreviewEventSubscriptionRequestObject{SubscriptionId: h.source.Id}); err == nil || len(requests) != 0 {
		t.Fatal("preview ran a write method")
	}
}

func TestUserLoadsAPluginFromDiskAtStartup(t *testing.T) {
	t.Parallel()
	h := newPollHost(t)
	ctx := t.Context()
	if err := os.WriteFile(filepath.Join(h.sourceDir, "draft.ts"), []byte(managedWebhook), 0600); err != nil {
		t.Fatal(err)
	}
	h.must(nil, h.StartSources(ctx))
	list, err := h.Catalog(ctx)
	if err != nil || len(list.Reloads) != 2 || list.Reloads[0].Name != "draft" || list.Reloads[0].Status != "active" ||
		len(list.Installed) != 2 || list.Installed[0].Manifest.Name != "draft" || !list.Installed[0].Enabled {
		t.Fatalf("expected the new source to compile and start enabled: %+v, %v", list, err)
	}
}

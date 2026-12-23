package pluginhost

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/event"
	"github.com/vaayne/dex/internal/task"
	"github.com/vaayne/dex/internal/vault/vaulttest"
	"github.com/vaayne/dex/internal/vmbudget"
)

// The tests in this file do not call t.Parallel. They share the process-wide VM budget of four
// slots, and a parallel run would skip polls for lack of a slot.

// feedScript asks the upstream test server for one page. The server decides the poll result.
// A fetch error becomes Event content, so a test can read the host decision.
const feedScript = `globalThis.dexPlugin = {
  async poll(req) {
    const page = req.cursor?.page ?? 1;
    const url = (req.config.url ?? req.config.origin) + "/page/" + page;
    let res;
    try {
      res = await dex.fetch({ url, credential: req.credentials.token });
    } catch (e) {
      return { events: [{ changeKey: "fetch-error:" + (req.config.url ? "configured" : "origin"), type: "item.seen", objects: [{ type: "item", key: "error" }], summary: String(e.message ?? e), occurredAt: "2026-11-21T03:00:00Z" }], cursor: req.cursor };
    }
    if (res.status !== 200) throw new Error("upstream status " + res.status);
    return JSON.parse(res.body);
  },
  async webhook(req) {
    try {
      await dex.fetch({ url: req.config.origin + "/page/1" });
      return { response: { status: 500, body: "fetch ran" }, events: [] };
    } catch (e) {
      return { response: { status: 403, body: String(e.message ?? e) }, events: [] };
    }
  },
};`

type feed struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	pages    map[int]string
	requests []string
	// before runs in the request, before the response. A test can change the Source here.
	before func(r *http.Request)
}

func newFeed(t *testing.T) *feed {
	f := &feed{t: t, pages: map[int]string{}}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.URL.Path)
		before := f.before
		page, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/page/"))
		body, ok := f.pages[page]
		f.mu.Unlock()
		if before != nil {
			before(r)
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *feed) set(page int, result string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pages[page] = result
}

func (f *feed) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

type pollHost struct {
	*Service
	t      *testing.T
	conn   *sql.DB
	feed   *feed
	clock  time.Time
	source api.Source
}

// newPollHost installs and enables a poll plugin with one Source that has a Task Bot.
func newPollHost(t *testing.T) *pollHost {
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
	tasks := task.New(conn, func(int64) {})
	s, err := New(t.Context(), conn, event.New(conn, tasks), vaulttest.Open(t, conn, dir), dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	f := newFeed(t)
	h := &pollHost{Service: s, t: t, conn: conn, feed: f, clock: time.UnixMilli(1_800_000_000_000)}
	s.now = func() time.Time { return h.clock }
	s.fetchClient = f.srv.Client()
	manifest := `{"apiVersion":2,"name":"feed","version":"1.0.0","sources":{
		"config":{"schema":{"type":"object"},"secrets":["token"]},
		"fetch":{"origins":["` + f.srv.URL + `"]},
		"webhook":{"maxBody":1024},"poll":{"intervalSeconds":60}}}`
	h.install(manifest, feedScript)
	row, err := s.q.GetInstalledPlugin(ctx, "feed")
	if err != nil {
		t.Fatal(err)
	}
	h.must(s.SetPluginModuleEnabled(ctx, api.SetPluginModuleEnabledRequestObject{
		Name: "feed", Module: "sources", Body: &api.PluginModuleEnableInput{Enabled: true, Digest: row.Digest},
	}))
	created, err := s.CreateSource(ctx, api.CreateSourceRequestObject{Body: &api.CreateSourceInput{Plugin: "feed", BotId: "default",
		Name: "Feed", Enabled: true, Config: api.PluginConfig{"origin": f.srv.URL},
	}})
	if err != nil {
		t.Fatal(err)
	}
	h.source = api.Source(created.(api.CreateSource201JSONResponse))
	h.must(s.SetSourceSecret(ctx, api.SetSourceSecretRequestObject{SourceId: h.source.Id, Secret: "token", Body: &api.PluginSecretInput{Value: new("synthetic-feed-token")}}))
	return h
}

func (h *pollHost) install(manifest, script string) {
	h.t.Helper()
	pkg, err := h.inspect(manifest, script)
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.InstallPlugin(h.t.Context(), pkg); err != nil {
		h.t.Fatal(err)
	}
}

func (h *pollHost) inspect(manifest, script string) (api.InstallPluginRequestObject, error) {
	entry := "index.js"
	files := sourceFixture(manifest, script)
	view, err := h.InspectPlugin(h.t.Context(), api.InspectPluginRequestObject{Body: &api.PluginPackageInput{Entry: &entry, Files: &files}})
	if err != nil {
		return api.InstallPluginRequestObject{}, err
	}
	pkg := view.(api.InspectPlugin200JSONResponse)
	return api.InstallPluginRequestObject{Body: &api.InstallPluginJSONRequestBody{Entry: &entry, Files: &files, Digest: pkg.Digest, Permissions: pkg.Permissions}}, nil
}

func (h *pollHost) must(_ any, err error) {
	h.t.Helper()
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *pollHost) count(query string) int {
	h.t.Helper()
	var n int
	if err := h.conn.QueryRowContext(h.t.Context(), query).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

func (h *pollHost) cursor() string {
	h.t.Helper()
	var cursor sql.NullString
	if err := h.conn.QueryRowContext(h.t.Context(), "SELECT poll_cursor FROM sources WHERE id = ?", h.source.Id).Scan(&cursor); err != nil {
		h.t.Fatal(err)
	}
	return cursor.String
}

func (h *pollHost) lastError() string {
	h.t.Helper()
	var last string
	if err := h.conn.QueryRowContext(h.t.Context(), "SELECT last_error FROM sources WHERE id = ?", h.source.Id).Scan(&last); err != nil {
		h.t.Fatal(err)
	}
	return last
}

func (h *pollHost) events() int { return h.count("SELECT count(*) FROM events") }

// item is an item.changed Event, which has both rights.
func item(id, key string) string {
	return `{"type":"item.changed","changeKey":"change:` + id + `","objects":[{"type":"item","key":"` + key + `"}],"title":"Item ` + key + `","occurredAt":"2026-11-21T03:00:00Z"}`
}

func TestUserPreviewsPollWithoutChangingPluginData(t *testing.T) {
	t.Parallel()
	h := newPollHost(t)
	ctx := t.Context()
	manifest := `{"apiVersion":2,"name":"feed","version":"2","sources":{
		"config":{"schema":{"type":"object"},"secrets":["token"]},
		"fetch":{"origins":["` + h.feed.srv.URL + `"]},"webhook":{"maxBody":1024},"poll":{"intervalSeconds":60}}}`
	h.install(manifest, `globalThis.dexPlugin = {
		webhook() {},
		async poll() {
			if (await dex.kv.get("seen")) return {events: []};
			if (await dex.fs.readText("existing.txt") !== "original" ||
			    await dex.fs.readBytes("existing.txt") !== "b3JpZ2luYWw=" ||
			    (await dex.fs.list()).length !== 1 ||
			    (await dex.fs.stat("existing.txt")).size !== 8 ||
			    await dex.kv.get("keep") !== true ||
			    (await dex.kv.list()).length !== 1) throw Error("cannot read plugin data");
			for (const mutate of [
				() => dex.kv.set("seen", true),
				() => dex.kv.delete("keep"),
				() => dex.fs.writeText("article.txt", "archive"),
				() => dex.fs.writeBytes("bytes.bin", "AA=="),
				() => dex.fs.mkdir("new-dir"),
				() => dex.fs.remove("existing.txt"),
			]) {
				try { await mutate(); } catch {}
			}
			return {events: [`+item("a", "1")+`]};
		},
	};`)
	if err := h.Data().WriteText(ctx, "feed", "existing.txt", "original"); err != nil {
		t.Fatal(err)
	}
	if err := h.Data().SetKV(ctx, "feed", "keep", []byte("true"), 0); err != nil {
		t.Fatal(err)
	}

	// Preview can read the stored data and returns the article without changing the store.
	result, err := h.PreviewSource(ctx, api.PreviewSourceRequestObject{SourceId: h.source.Id})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.(api.PreviewSource200JSONResponse).Events) != 1 {
		t.Fatalf("preview omitted the article: %+v", result)
	}
	if files, err := h.Data().ListFiles(ctx, "feed", "."); err != nil || len(files) != 1 || files[0].Path != "existing.txt" {
		t.Errorf("preview changed files: %+v, %v", files, err)
	}
	if content, err := h.Data().ReadText(ctx, "feed", "existing.txt"); err != nil || content != "original" {
		t.Errorf("preview changed the existing file: %q, %v", content, err)
	}
	if keys, err := h.Data().ListKV(ctx, "feed", ""); err != nil || len(keys) != 1 || keys[0].Key != "keep" {
		t.Errorf("preview changed KV: %+v, %v", keys, err)
	}

	// The next regular poll still delivers the article and writes the archive.
	h.PollDue(ctx)
	if h.events() != 1 {
		t.Errorf("regular poll skipped the article: %s", h.lastError())
	}
	if content, err := h.Data().ReadText(ctx, "feed", "article.txt"); err != nil || content != "archive" {
		t.Errorf("regular poll did not archive the article: %q, %v", content, err)
	}
}

func TestUserPollsAPageThatCommitsWholeOrNotAtAll(t *testing.T) {
	h := newPollHost(t)
	ctx := t.Context()

	// Given a page whose second Event has no object.
	bad := `{"changeKey":"b","type":"item.changed","objects":[],"occurredAt":"2026-11-21T03:00:00Z"}`
	h.feed.set(1, `{"events":[`+item("a", "1")+`,`+bad+`],"cursor":{"page":2}}`)
	h.PollDue(ctx)
	// Then the poll writes no Event and keeps its cursor.
	if n := h.events(); n != 0 || h.cursor() != "" || h.lastError() == "" {
		t.Fatalf("a failed page committed state: %d Events, cursor %q, error %q", n, h.cursor(), h.lastError())
	}

	// When the next run reads the same page and it is valid now.
	h.feed.set(1, `{"events":[`+item("a", "1")+`,`+item("b", "2")+`],"cursor":{"page":2}}`)
	h.clock = h.clock.Add(time.Minute)
	h.PollDue(ctx)
	if got := h.feed.seen(); len(got) != 2 || got[1] != "/page/1" {
		t.Fatalf("the retry must read the same page: %v", got)
	}
	if n := h.events(); n != 2 || h.cursor() != `{"page":2}` || h.lastError() != "" {
		t.Fatalf("the valid page did not commit with its cursor: %d Events, cursor %q, error %q", n, h.cursor(), h.lastError())
	}
	if n := h.count("SELECT count(*) FROM tasks"); n != 0 {
		t.Fatalf("Source collection created %d Tasks", n)
	}

	// When the next page repeats both Events.
	h.feed.set(2, `{"events":[`+item("a", "1")+`,`+item("b", "2")+`],"cursor":{"page":3}}`)
	h.clock = h.clock.Add(30 * time.Second)
	h.PollDue(ctx)
	if got := h.feed.seen(); len(got) != 2 {
		t.Fatalf("a poll ran before its interval: %v", got)
	}
	h.clock = h.clock.Add(30 * time.Second)
	h.PollDue(ctx)
	// Then the duplicates add nothing, and the cursor still moves.
	if n := h.events(); n != 2 || h.cursor() != `{"page":3}` {
		t.Fatalf("a duplicate page: %d Events, cursor %q", n, h.cursor())
	}

}

func TestUserPollReadsAtMostTenPagesInOneRun(t *testing.T) {
	h := newPollHost(t)
	for page := 1; page <= 20; page++ {
		h.feed.set(page, `{"events":[],"cursor":{"page":`+strconv.Itoa(page+1)+`},"again":true}`)
	}
	h.PollDue(t.Context())
	if got := h.feed.seen(); len(got) != 10 || h.cursor() != `{"page":11}` {
		t.Fatalf("want 10 pages and the saved cursor: %v, cursor %q", got, h.cursor())
	}
	h.clock = h.clock.Add(time.Minute)
	h.PollDue(t.Context())
	if got := h.feed.seen(); len(got) != 20 || got[10] != "/page/11" {
		t.Fatalf("the next run must continue from the cursor: %v", got)
	}
}

func TestUserPollResultIsDiscardedWhenTheSourceChanges(t *testing.T) {
	h := newPollHost(t)
	ctx := t.Context()
	h.feed.set(1, `{"events":[`+item("a", "1")+`],"cursor":{"page":2}}`)

	// When the Owner edits the Source while the plugin waits for the upstream response.
	h.feed.before = func(*http.Request) {
		h.feed.before = nil
		settings := api.SourceSettings{Name: "Feed", Enabled: true, Config: api.PluginConfig{"origin": h.feed.srv.URL, "edited": true}}
		h.must(h.UpdateSource(ctx, api.UpdateSourceRequestObject{SourceId: h.source.Id, Body: &settings}))
	}
	h.PollDue(ctx)
	// Then the result of the old configuration commits nothing.
	if n := h.events(); n != 0 || h.cursor() != "" {
		t.Fatalf("a stale poll committed: %d Events, cursor %q", n, h.cursor())
	}

	// When the Owner disables the Source, the poll does not run.
	settings := api.SourceSettings{Name: "Feed", Enabled: false, Config: api.PluginConfig{"origin": h.feed.srv.URL}}
	h.must(h.UpdateSource(ctx, api.UpdateSourceRequestObject{SourceId: h.source.Id, Body: &settings}))
	h.clock = h.clock.Add(time.Hour)
	before := len(h.feed.seen())
	h.PollDue(ctx)
	if got := h.feed.seen(); len(got) != before {
		t.Fatalf("a disabled Source polled: %v", got)
	}
}

func TestUserPollStopsWithoutWritesAtShutdown(t *testing.T) {
	h := newPollHost(t)
	h.feed.set(1, `{"events":[`+item("a", "1")+`],"cursor":{"page":2}}`)
	ctx, cancel := context.WithCancel(t.Context())
	h.feed.before = func(r *http.Request) {
		cancel()
		<-r.Context().Done()
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.PollDue(ctx)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the poll did not stop after shutdown")
	}
	if n := h.events(); n != 0 || h.cursor() != "" {
		t.Fatalf("a canceled poll committed: %d Events, cursor %q", n, h.cursor())
	}
}

func TestUserPluginFetchReachesOnlyApprovedOrigins(t *testing.T) {
	h := newPollHost(t)
	ctx := t.Context()

	// Given a Source config that points the plugin at an origin that the Owner did not approve.
	settings := api.SourceSettings{Name: "Feed", Enabled: true, Config: api.PluginConfig{"origin": h.feed.srv.URL, "url": "https://unapproved.example"}}
	h.must(h.UpdateSource(ctx, api.UpdateSourceRequestObject{SourceId: h.source.Id, Body: &settings}))
	h.PollDue(ctx)
	var content string
	if err := h.conn.QueryRowContext(ctx, "SELECT summary FROM events WHERE event_type = 'item.seen'").Scan(&content); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content, "not approved") || len(h.feed.seen()) != 0 {
		t.Fatalf("dex.fetch must refuse the origin before a request: %q, requests %v", content, h.feed.seen())
	}

	// Given an approved origin with a response above the limit.
	settings.Config = api.PluginConfig{"origin": h.feed.srv.URL}
	h.must(h.UpdateSource(ctx, api.UpdateSourceRequestObject{SourceId: h.source.Id, Body: &settings}))
	h.feed.set(1, strings.Repeat("x", maxFetchResponse+1))
	h.clock = h.clock.Add(time.Minute)
	h.PollDue(ctx)
	if err := h.conn.QueryRowContext(ctx, "SELECT summary FROM events WHERE event_type = 'item.seen' ORDER BY rowid DESC LIMIT 1").Scan(&content); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content, "exceeds") {
		t.Fatalf("dex.fetch must refuse a large response: %q", content)
	}

	// A webhook handler has no network access.
	body := "{}"
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/hooks/sources/"+h.source.Id, strings.NewReader(body))
	r.SetPathValue("id", h.source.Id)
	h.ServeWebhook(w, r)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "not available") || len(h.feed.seen()) != 1 {
		t.Fatalf("a webhook reached the network: %d %q", w.Code, w.Body.String())
	}
}

func TestUserCannotInstallAPollThatBreaksTheContract(t *testing.T) {
	h := newPollHost(t)
	base := func(trigger, fetch string) string {
		return `{"apiVersion":2,"name":"other","version":"1.0.0","sources":{"config":{"schema":{"type":"object"},"secrets":[]},` + fetch +
			trigger + `"webhook":null}}`
	}
	for name, tc := range map[string]struct{ manifest, script string }{
		"poll faster than one minute": {base(`"poll":{"intervalSeconds":59},`, ""), feedScript},
		"origin with a path":          {base(`"poll":{"intervalSeconds":60},`, `"fetch":{"origins":["https://api.example.com/v1"]},`), feedScript},
		"plain HTTP origin":           {base(`"poll":{"intervalSeconds":60},`, `"fetch":{"origins":["http://api.example.com"]},`), feedScript},
		"no trigger":                  {base("", ""), feedScript},
		"missing poll handler":        {base(`"poll":{"intervalSeconds":60},`, ""), `globalThis.dexPlugin = { webhook() {} };`},
	} {
		pkg, err := h.inspect(tc.manifest, tc.script)
		if err == nil {
			_, err = h.InstallPlugin(t.Context(), pkg)
		}
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: want an invalid package, got %v", name, err)
		}
	}
	if n := h.count("SELECT count(*) FROM plugins WHERE name = 'other'"); n != 0 {
		t.Fatalf("an invalid package was installed")
	}
}

func TestUserPollWaitsWhenTheVMBudgetIsFull(t *testing.T) {
	h := newPollHost(t)
	h.feed.set(1, `{"events":[`+item("a", "1")+`]}`)
	for range 4 {
		release, err := vmbudget.PluginOptions(t.TempDir()).AcquireWorker()
		if err != nil {
			t.Fatal(err)
		}
		defer release()
	}
	h.PollDue(t.Context())
	if got := h.feed.seen(); len(got) != 0 || h.events() != 0 || h.lastError() != "" {
		t.Fatalf("a poll ran without a VM slot: %v", got)
	}
	if n := h.count("SELECT count(*) FROM sources WHERE polled_at IS NULL"); n != 1 {
		t.Fatal("a skipped poll must stay due")
	}
}

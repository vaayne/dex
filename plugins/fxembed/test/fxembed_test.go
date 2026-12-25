package fxembedtest

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"uuid"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/pluginhost"
)

type recordedRequest struct {
	Path      string
	UserAgent string
	Accept    string
	Auth      string
}

type fakeFxTwitter struct {
	mu       sync.Mutex
	requests []recordedRequest
	status   map[string]int
	body     map[string]string
}

func newFakeFxTwitter() *fakeFxTwitter {
	return &fakeFxTwitter{status: map[string]int{}, body: map[string]string{}}
}

func (f *fakeFxTwitter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, recordedRequest{
		Path:      r.URL.RequestURI(),
		UserAgent: r.Header.Get("User-Agent"),
		Accept:    r.Header.Get("Accept"),
		Auth:      r.Header.Get("Authorization"),
	})
	status := f.status[r.URL.RequestURI()]
	if status == 0 {
		status = f.status[r.URL.Path]
	}
	if status == 0 {
		status = http.StatusOK
	}
	body := f.body[r.URL.RequestURI()]
	if body == "" {
		body = f.body[r.URL.Path]
	}
	if body == "" {
		body = `{"code":404,"message":"not found"}`
		status = http.StatusNotFound
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func (f *fakeFxTwitter) snapshot() []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedRequest(nil), f.requests...)
}

type fxDex struct {
	t   *testing.T
	app *app.App
	srv *httptest.Server
	mu  sync.Once
}

func startFxDex(t *testing.T, dataDir string, upstream *httptest.Server) *fxDex {
	t.Helper()
	home := t.TempDir()
	cfg := app.Config{
		DataDir:          dataDir,
		Home:             home,
		ToolEnv:          map[string]string{"PATH": os.Getenv("PATH"), "HOME": home, "DEX_DATA_DIR": dataDir},
		FakeModel:        true,
		BuiltinPlugins:   pluginhost.DefaultBuiltins(),
		PluginHTTPClient: fxHTTPClient(t, upstream),
		PluginPollCheck:  50 * time.Millisecond,
	}
	srv := httptest.NewUnstartedServer(nil)
	cfg.CLIMCPURL = "http://" + srv.Listener.Addr().String() + engine.CLIMCPPath
	a, err := app.Start(t.Context(), cfg)
	if err != nil {
		srv.Close()
		t.Fatal(err)
	}
	srv.Config.Handler = a.Handler()
	srv.Start()
	d := &fxDex{t: t, app: a, srv: srv}
	t.Cleanup(d.stop)
	return d
}

func (d *fxDex) stop() {
	d.mu.Do(func() {
		d.srv.CloseClientConnections()
		d.srv.Close()
		_ = d.app.Close()
	})
}

func (d *fxDex) call(method, path string, body any) (int, string) {
	d.t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			d.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(d.t.Context(), method, d.srv.URL+path, reader)
	if err != nil {
		d.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := d.srv.Client().Do(req)
	if err != nil {
		d.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		d.t.Fatal(err)
	}
	return resp.StatusCode, string(raw)
}

func (d *fxDex) must(method, path string, body, out any, want ...int) {
	d.t.Helper()
	status, raw := d.call(method, path, body)
	expected := http.StatusOK
	if len(want) > 0 {
		expected = want[0]
	}
	if status != expected {
		d.t.Fatalf("%s %s: status %d want %d: %s", method, path, status, expected, raw)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(raw), out); err != nil {
			d.t.Fatalf("%s %s: decode %v: %s", method, path, err, raw)
		}
	}
}

func (d *fxDex) eventually(what string, cond func() (bool, any)) {
	d.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	var last any
	for time.Now().Before(deadline) {
		ok, state := cond()
		last = state
		if ok {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	d.t.Fatalf("timed out waiting for %s; last=%v", what, last)
}

type fxItem struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	Status string `json:"status"`
}

func (d *fxDex) taskTool(botID string, sessionID int64, name string, args any) string {
	d.t.Helper()
	messageID := uuid.NewV7().String()
	payload := map[string]string{"id": messageID, "text": name + " " + mustJSON(d.t, args)}
	d.must(http.MethodPost, fmt.Sprintf("/api/bots/%s/sessions/%d/messages", botID, sessionID), payload, nil, http.StatusAccepted)
	return d.waitAssistant(botID, sessionID, messageID)
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (d *fxDex) waitAssistant(botID string, sessionID int64, messageID string) string {
	d.t.Helper()
	ctx, cancel := context.WithCancel(d.t.Context())
	defer cancel()
	timer := time.AfterFunc(30*time.Second, cancel)
	defer timer.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/bots/%s/sessions/%d/events", d.srv.URL, botID, sessionID), nil)
	if err != nil {
		d.t.Fatal(err)
	}
	resp, err := d.srv.Client().Do(req)
	if err != nil {
		d.t.Fatalf("watch session: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		d.t.Fatalf("watch: status %d content-type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	var items []fxItem
	running := false
	answer := func() (string, bool) {
		if running {
			return "", false
		}
		index := -1
		for i, item := range items {
			if item.ID == messageID && item.Kind == "user" {
				index = i
				break
			}
		}
		if index < 0 {
			return "", false
		}
		for _, item := range items[index+1:] {
			if item.Kind == "user" || item.Kind == "wake" {
				break
			}
			if item.Kind == "assistant" {
				return item.Text, true
			}
		}
		return "", false
	}
	apply := func(item fxItem) {
		for i := range items {
			if items[i].ID == item.ID {
				items[i] = item
				return
			}
		}
		items = append(items, item)
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(nil, 16<<20)
	var data string
	for scanner.Scan() {
		line := scanner.Text()
		if payload, ok := strings.CutPrefix(line, "data: "); ok {
			data = payload
			continue
		}
		if line != "" || data == "" {
			continue
		}
		var ev struct {
			Type    string   `json:"type"`
			Items   []fxItem `json:"items"`
			Item    *fxItem  `json:"item"`
			Text    string   `json:"text"`
			ID      string   `json:"id"`
			Running bool     `json:"running"`
		}
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			d.t.Fatalf("decode session event: %v", err)
		}
		data = ""
		switch ev.Type {
		case "snapshot":
			items = append([]fxItem(nil), ev.Items...)
			running = ev.Running
		case "item":
			if ev.Item != nil {
				apply(*ev.Item)
			}
		case "append":
			for i := range items {
				if items[i].ID == ev.ID {
					items[i].Text += ev.Text
					break
				}
			}
		case "run":
			running = ev.Running
		}
		if text, ok := answer(); ok {
			return text
		}
	}
	if ctx.Err() != nil {
		d.t.Fatalf("timed out waiting for assistant answer; items=%+v running=%v", items, running)
	}
	if err := scanner.Err(); err != nil {
		d.t.Fatalf("session event stream: %v", err)
	}
	d.t.Fatalf("session event stream ended without an answer; items=%+v running=%v", items, running)
	return ""
}

func fxHTTPClient(t *testing.T, srv *httptest.Server) *http.Client {
	t.Helper()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	addr := srv.Listener.Addr().String()
	var dialer net.Dialer
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "example.com", MinVersion: tls.VersionTLS12},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, addr)
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func TestUserInstallsAndCallsFxembedToolsAgainstSyntheticUpstream(t *testing.T) {
	// The host plugin VM budget is process-wide; keep this full-host case sequential.
	fake := newFakeFxTwitter()
	const postID = "2010751592346030461"
	const authorID = "9999999999999999999"
	item := map[string]any{
		"id":         postID,
		"author":     map[string]any{"id": authorID, "screen_name": "demo", "name": "Demo"},
		"text":       "Synthetic post about recent updates",
		"created_at": "2026-01-12T00:00:00.000Z",
		"likes":      7,
		"media":      map[string]any{"all": []any{map[string]any{"url": "https://pbs.twimg.com/example"}}},
		"article": map[string]any{"title": "Synthetic article", "content": map[string]any{"blocks": []any{
			map[string]any{"text": "Short synthetic article body."},
		}}},
	}
	fake.body["/2/status/"+postID] = mustJSON(t, map[string]any{"code": 200, "status": item})
	fake.body["/2/profile/demo"] = mustJSON(t, map[string]any{"code": 200, "user": map[string]any{
		"id": authorID, "screen_name": "demo", "name": "Demo", "followers": 12,
	}})
	fake.status["/2/profile/id:"+authorID+"/statuses?count=10"] = http.StatusNotFound
	fake.body["/2/profile/id:"+authorID+"/statuses?count=10"] = `{"code":404,"message":"timeline unavailable"}`
	upstream := httptest.NewTLSServer(fake)
	t.Cleanup(upstream.Close)

	dataDir := t.TempDir()
	d := startFxDex(t, dataDir, upstream)
	sourcePath := filepath.Join("..", "fxembed.ts")
	source, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"fxembed.ts": string(source)}
	var installed api.InstalledPlugin
	d.must(http.MethodPost, "/api/settings/plugins", api.PluginPackageInput{Entry: new("fxembed.ts"), Files: &files}, &installed)
	d.must(http.MethodPut, "/api/settings/plugins/fxembed/enabled", api.PluginEnableInput{Enabled: true}, nil)
	if installed.Manifest.Name != "fxembed" || installed.Manifest.Version != "1.1.1" || installed.Manifest.Tools == nil ||
		installed.Manifest.Tools.Fetch == nil || len(installed.Manifest.Tools.Fetch.Origins) != 1 ||
		installed.Manifest.Tools.Fetch.Origins[0].Origin != "https://api.fxtwitter.com" || len(installed.Manifest.Tools.Config.Secrets) != 0 {
		t.Fatalf("installed fxembed manifest = %+v", installed.Manifest)
	}
	var stored api.PluginSourceFile
	d.must(http.MethodGet, "/api/settings/plugins/source/file?path=fxembed.ts", nil, &stored)
	if stored.Content != string(source) {
		t.Fatal("stored fxembed source differs from plugins/fxembed/fxembed.ts")
	}

	var created struct {
		ID string `json:"id"`
	}
	d.must(http.MethodPost, "/api/bots", map[string]any{
		"name": "Fx Bot", "provider": "faux", "modelId": "tool", "thinkingLevel": "off",
	}, &created, http.StatusCreated)
	bot := created.ID
	var session struct {
		ID int64 `json:"id"`
	}
	d.must(http.MethodGet, "/api/bots/"+bot+"/sessions/main", nil, &session)

	refs := []api.BotPluginToolRef{}
	for _, name := range []string{"status", "thread", "profile", "recent"} {
		refs = append(refs, api.BotPluginToolRef{Plugin: "fxembed", Tool: name})
	}
	var selected api.BotPluginToolList
	d.must(http.MethodPut, "/api/bots/"+bot+"/integrations/plugin-tools", api.BotPluginToolSelection{Tools: refs}, &selected)
	if len(selected.Tools) != 4 {
		t.Fatalf("tool list = %+v", selected.Tools)
	}
	for _, tool := range selected.Tools {
		if !tool.Selected || tool.Permissions.Fetch == nil || len(tool.Permissions.Fetch.Origins) != 1 ||
			tool.Permissions.Fetch.Origins[0].Origin != "https://api.fxtwitter.com" || len(tool.Permissions.Secrets) != 0 {
			t.Fatalf("unexpected tool permissions: %+v", tool)
		}
	}
	d.eventually("tools reload", func() (bool, any) {
		var info struct {
			ReloadPending bool `json:"reloadPending"`
		}
		d.must(http.MethodGet, "/api/bots/"+bot+"/integrations", nil, &info)
		return !info.ReloadPending, info
	})

	status := d.taskTool(bot, session.ID, "fxembed_status", map[string]any{"post": "https://twitter.com/demo/status/" + postID + "?s=20#share"})
	if !strings.HasPrefix(status, "tool: ") {
		t.Fatalf("status tool result = %q", status)
	}
	var statusOut struct {
		Source    string `json:"source"`
		Untrusted bool   `json:"untrusted"`
		Original  string `json:"original_url"`
		Status    struct {
			ID      string   `json:"id"`
			Likes   int      `json:"likes"`
			Media   []string `json:"media"`
			Article struct {
				State      string `json:"state"`
				NextOffset *int   `json:"next_offset"`
			} `json:"article"`
		} `json:"status"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(status, "tool: ")), &statusOut); err != nil {
		t.Fatalf("decode status output: %v: %s", err, status)
	}
	if statusOut.Source != "FxEmbed" || !statusOut.Untrusted || statusOut.Original != "https://twitter.com/demo/status/"+postID ||
		statusOut.Status.ID != postID || statusOut.Status.Likes != 7 || len(statusOut.Status.Media) != 1 ||
		statusOut.Status.Article.State != "returned_blocks" || statusOut.Status.Article.NextOffset != nil {
		t.Fatalf("status output = %+v", statusOut)
	}

	profile := d.taskTool(bot, session.ID, "fxembed_profile", map[string]any{"handle": "@demo"})
	if !strings.HasPrefix(profile, "tool: ") || !strings.Contains(profile, `"screen_name":"demo"`) || !strings.Contains(profile, `"id":"`+authorID+`"`) {
		t.Fatalf("profile tool result = %q", profile)
	}

	recent := d.taskTool(bot, session.ID, "fxembed_recent", map[string]any{"handle": "id:" + authorID})
	if !strings.Contains(recent, "HTTP_404_NOT_FOUND_OR_UNAVAILABLE") || !strings.HasPrefix(recent, "tool error: ") {
		t.Fatalf("recent error result = %q", recent)
	}

	requests := fake.snapshot()
	if len(requests) != 3 {
		t.Fatalf("upstream requests = %+v", requests)
	}
	wantPaths := []string{"/2/status/" + postID, "/2/profile/demo", "/2/profile/id:" + authorID + "/statuses?count=10"}
	for i, req := range requests {
		if req.Path != wantPaths[i] || req.UserAgent != "Dex-FxEmbed/1.1.1" || req.Accept != "application/json" || req.Auth != "" {
			t.Fatalf("request %d = %+v", i, req)
		}
	}

	// A Bot without grants cannot call the tool.
	var other struct {
		ID string `json:"id"`
	}
	d.must(http.MethodPost, "/api/bots", map[string]any{
		"name": "Fx Other", "provider": "faux", "modelId": "tool", "thinkingLevel": "off",
	}, &other, http.StatusCreated)
	var otherSession struct {
		ID int64 `json:"id"`
	}
	d.must(http.MethodGet, "/api/bots/"+other.ID+"/sessions/main", nil, &otherSession)
	denied := d.taskTool(other.ID, otherSession.ID, "fxembed_status", map[string]any{"post": postID})
	if !strings.HasPrefix(denied, "tool error: ") {
		t.Fatalf("ungranted Bot tool result = %q", denied)
	}
	if got := len(fake.snapshot()); got != 3 {
		t.Fatalf("ungranted Bot reached upstream: %d requests", got)
	}
}

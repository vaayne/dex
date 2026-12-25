package emailtest

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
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

const pluginName = "mail"

type mailDex struct {
	t       *testing.T
	dataDir string
	app     *app.App
	srv     *httptest.Server
	stopFn  sync.Once
}

func startMailDex(t *testing.T, dataDir string, upstream *httptest.Server) *mailDex {
	t.Helper()
	home := t.TempDir()
	cfg := app.Config{
		DataDir:          dataDir,
		Home:             home,
		ToolEnv:          map[string]string{"PATH": os.Getenv("PATH"), "HOME": home, "DEX_DATA_DIR": dataDir},
		FakeModel:        true,
		BuiltinPlugins:   pluginhost.DefaultBuiltins(),
		PluginHTTPClient: gmailClient(t, upstream),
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
	d := &mailDex{t: t, dataDir: dataDir, app: a, srv: srv}
	t.Cleanup(d.stop)
	return d
}

func (d *mailDex) stop() {
	d.stopFn.Do(func() {
		d.srv.CloseClientConnections()
		d.srv.Close()
		_ = d.app.Close()
	})
}

func (d *mailDex) call(t *testing.T, method, path string, body any) (int, string) {
	t.Helper()
	var r io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, d.srv.URL+path, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := d.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(raw)
}

func (d *mailDex) must(t *testing.T, method, path string, body, out any, want ...int) {
	t.Helper()
	status, raw := d.call(t, method, path, body)
	expected := http.StatusOK
	if len(want) > 0 {
		expected = want[0]
	}
	if status != expected {
		t.Fatalf("%s %s: status %d want %d: %s", method, path, status, expected, raw)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(raw), out); err != nil {
			t.Fatalf("%s %s: decode %v: %s", method, path, err, raw)
		}
	}
}

func eventually(t *testing.T, what string, cond func() (bool, any)) {
	t.Helper()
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
	t.Fatalf("timed out waiting for %s; last=%v", what, last)
}

func controlWriteDB(t *testing.T, dir string) *sql.DB {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "control.sqlite")+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func countRows(t *testing.T, conn *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := conn.QueryRowContext(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func mailPackageFiles(t *testing.T) map[string]string {
	t.Helper()
	root, err := filepath.Abs("../mail")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	read := func(relative string) {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(relative)))
		if err != nil {
			t.Fatal(err)
		}
		files[relative] = string(data)
	}
	read("index.ts")
	entries, err := os.ReadDir(filepath.Join(root, "lib"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".ts") || strings.HasSuffix(entry.Name(), ".d.ts") {
			continue
		}
		read("lib/" + entry.Name())
	}
	return files
}

func installMailPlugin(t *testing.T, d *mailDex) api.InstalledPlugin {
	t.Helper()
	files := mailPackageFiles(t)
	var installed api.InstalledPlugin
	d.must(t, http.MethodPost, "/api/settings/plugins", api.PluginPackageInput{Entry: new("index.ts"), Files: &files}, &installed)
	d.must(t, http.MethodPut, "/api/settings/plugins/"+pluginName+"/enabled", api.PluginEnableInput{Enabled: true}, nil)
	// The HTTP package store must contain the exact bytes from the local mail/ tree.
	for relative, source := range files {
		var stored api.PluginSourceFile
		d.must(t, http.MethodGet, "/api/settings/plugins/source/file?path="+pluginName+"/"+relative, nil, &stored)
		if stored.ReadOnly || stored.Content != source {
			t.Fatalf("stored source %s differs from local mail/%s (readOnly=%v, bytes %d vs %d)", stored.Path, relative, stored.ReadOnly, len(stored.Content), len(source))
		}
	}
	return installed
}

func createBot(t *testing.T, d *mailDex, name string) string {
	t.Helper()
	var created struct {
		ID string `json:"id"`
	}
	d.must(t, http.MethodPost, "/api/bots", map[string]any{
		"name": name, "provider": "faux", "modelId": "echo", "thinkingLevel": "off",
	}, &created, http.StatusCreated)
	if created.ID == "" {
		t.Fatal("created bot has no ID")
	}
	return created.ID
}

type botState struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Provider         string `json:"provider"`
	ModelID          string `json:"modelId"`
	ThinkingLevel    string `json:"thinkingLevel"`
	Instructions     string `json:"instructions"`
	Avatar           string `json:"avatar"`
	MainInstructions string `json:"mainInstructions,omitempty"`
	WorkInstructions string `json:"workInstructions,omitempty"`
	Workdir          struct {
		RunnerID string `json:"runnerId"`
		Path     string `json:"path"`
	} `json:"workdir"`
}

func setBotModel(t *testing.T, d *mailDex, botID, model string) {
	t.Helper()
	var current botState
	d.must(t, http.MethodGet, "/api/bots/"+botID, nil, &current)
	current.Provider = "faux"
	current.ModelID = model
	current.ThinkingLevel = "off"
	d.must(t, http.MethodPut, "/api/bots/"+botID, current, nil)
}

func mainSession(t *testing.T, d *mailDex, botID string) int64 {
	t.Helper()
	var info struct {
		ID int64 `json:"id"`
	}
	d.must(t, http.MethodGet, "/api/bots/"+botID+"/sessions/main", nil, &info)
	if info.ID == 0 {
		t.Fatal("main session has no ID")
	}
	return info.ID
}

type chatItem struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}

func waitAssistant(t *testing.T, d *mailDex, botID string, sessionID int64, messageID string) string {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	timer := time.AfterFunc(30*time.Second, cancel)
	defer timer.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/bots/%s/sessions/%d/events", d.srv.URL, botID, sessionID), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := d.srv.Client().Do(req)
	if err != nil {
		t.Fatalf("watch session: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("watch: status %d content-type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	var items []chatItem
	running := false
	answer := func() (string, bool) {
		if running {
			return "", false
		}
		index := -1
		for i, item := range items {
			if messageID == "" {
				if item.Kind == "user" {
					index = i
					break
				}
			} else if item.ID == messageID && item.Kind == "user" {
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
	apply := func(item chatItem) {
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
			Type    string     `json:"type"`
			Items   []chatItem `json:"items"`
			Item    *chatItem  `json:"item"`
			Text    string     `json:"text"`
			ID      string     `json:"id"`
			Running bool       `json:"running"`
		}
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			t.Fatalf("decode session event: %v", err)
		}
		data = ""
		switch ev.Type {
		case "snapshot":
			items = append([]chatItem(nil), ev.Items...)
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
		t.Fatalf("timed out waiting for assistant answer; items=%+v running=%v", items, running)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("session event stream: %v", err)
	}
	t.Fatalf("session event stream ended without an answer; items=%+v running=%v", items, running)
	return ""
}

func taskTool(t *testing.T, d *mailDex, botID string, sessionID int64, name string, args any) string {
	t.Helper()
	setBotModel(t, d, botID, "tool")
	data, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	messageID := uuid.NewV7().String()
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/%s/sessions/%d/messages", botID, sessionID), map[string]string{
		"id":   messageID,
		"text": name + " " + string(data),
	}, nil, http.StatusAccepted)
	return waitAssistant(t, d, botID, sessionID, messageID)
}

func createMailSubscription(t *testing.T, d *mailDex, botID, account, token string, notify bool, notifySet bool) api.EventSubscription {
	t.Helper()
	config := api.PluginConfig{"account": account}
	if notifySet {
		config["notify"] = notify
	}
	var created api.EventSubscription
	d.must(t, http.MethodPost, "/api/settings/events", api.CreateEventSubscriptionInput{
		Plugin:  pluginName,
		BotId:   botID,
		Name:    "Mail " + botID,
		Config:  config,
		Enabled: false,
	}, &created, http.StatusCreated)
	d.must(t, http.MethodPut, "/api/settings/events/"+created.Id+"/secrets/gmailAccessToken", api.PluginSecretInput{Value: &token}, nil, http.StatusNoContent)
	return enableMailSubscription(t, d, created.Id, created.Name, config)
}

func enableMailSubscription(t *testing.T, d *mailDex, id, name string, config api.PluginConfig) api.EventSubscription {
	t.Helper()
	var updated api.EventSubscription
	d.must(t, http.MethodPut, "/api/settings/events/"+id, api.EventSubscriptionSettings{
		Name:       name,
		Config:     config,
		Enabled:    true,
		Processing: &api.EventSubscriptionProcessing{Mode: "realtime"},
	}, &updated)
	return updated
}

func updateMailNotify(t *testing.T, d *mailDex, sub api.EventSubscription, notify bool) api.EventSubscription {
	t.Helper()
	account, _ := sub.Config["account"].(string)
	config := api.PluginConfig{"account": account, "notify": notify}
	return enableMailSubscription(t, d, sub.Id, sub.Name, config)
}

func setSubscriptionToken(t *testing.T, d *mailDex, subscriptionID, token string) {
	t.Helper()
	d.must(t, http.MethodPut, "/api/settings/events/"+subscriptionID+"/secrets/gmailAccessToken", api.PluginSecretInput{Value: &token}, nil, http.StatusNoContent)
}

func forcePoll(t *testing.T, conn *sql.DB, subscriptionID string) {
	t.Helper()
	if _, err := conn.ExecContext(t.Context(), "UPDATE event_subscriptions SET polled_at = 0 WHERE id = ?", subscriptionID); err != nil {
		t.Fatal(err)
	}
}

type pollCursor struct {
	V                 int    `json:"v"`
	Phase             string `json:"phase"`
	NS                string `json:"ns"`
	Account           string `json:"account"`
	HistoryID         string `json:"historyId"`
	BaselineHistoryID string `json:"baselineHistoryId"`
	Progress          *struct {
		PageToken *string `json:"pageToken"`
		Skip      int     `json:"skip"`
	} `json:"progress"`
}

func subscriptionCursor(t *testing.T, conn *sql.DB, id string) (pollCursor, string) {
	t.Helper()
	var raw sql.NullString
	var lastError string
	if err := conn.QueryRowContext(t.Context(), "SELECT poll_cursor, coalesce(last_error, '') FROM event_subscriptions WHERE id = ?", id).Scan(&raw, &lastError); err != nil {
		t.Fatal(err)
	}
	var cursor pollCursor
	if raw.Valid && raw.String != "" {
		if err := json.Unmarshal([]byte(raw.String), &cursor); err != nil {
			t.Fatalf("decode cursor %q: %v", raw.String, err)
		}
	}
	return cursor, lastError
}

func cachedMetaIDs(t *testing.T, dataDir, namespace string) []string {
	t.Helper()
	dir := filepath.Join(dataDir, "plugin-data", pluginName, namespace, "meta")
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		ids = append(ids, strings.TrimSuffix(entry.Name(), ".json"))
	}
	sort.Strings(ids)
	return ids
}

func cachedMessageExists(dataDir, namespace, id string) bool {
	_, err := os.Stat(filepath.Join(dataDir, "plugin-data", pluginName, namespace, "meta", id+".json"))
	return err == nil
}

func cachedBody(t *testing.T, dataDir, namespace, id string) string {
	t.Helper()
	metaPath := filepath.Join(dataDir, "plugin-data", pluginName, namespace, "meta", id+".json")
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	var meta struct {
		BodyDir    string `json:"bodyDir"`
		BodyChunks int    `json:"bodyChunks"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for i := 0; i < meta.BodyChunks; i++ {
		chunk, err := os.ReadFile(filepath.Join(dataDir, "plugin-data", pluginName, namespace, "body", id, meta.BodyDir, fmt.Sprintf("%d.txt", i)))
		if err != nil {
			t.Fatal(err)
		}
		out.Write(chunk)
	}
	return out.String()
}

func pluginLogs(t *testing.T, d *mailDex) []api.PluginLogEntry {
	t.Helper()
	var logs []api.PluginLogEntry
	d.must(t, http.MethodGet, "/api/settings/plugins/"+pluginName+"/logs", nil, &logs)
	return logs
}

type sessionRef struct {
	BotID     string `json:"botId"`
	SessionID int64  `json:"sessionId"`
	ReadOnly  bool   `json:"readOnly"`
}

// settleOpenEventBatchesForTest completes a fake-model triage batch without
// event_report. The faux echo model cannot call event_report, so tests use this
// only after verifying the real host created and routed the batch.
func settleOpenEventBatchesForTest(t *testing.T, conn *sql.DB, subscriptionID string) {
	t.Helper()
	tx, err := conn.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(t.Context(), "SELECT id, last_event_seq FROM event_batches WHERE subscription_id = ? AND settled_at IS NULL", subscriptionID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	type openBatch struct {
		id      string
		lastSeq int64
	}
	var open []openBatch
	for rows.Next() {
		var b openBatch
		if err := rows.Scan(&b.id, &b.lastSeq); err != nil {
			t.Fatal(err)
		}
		open = append(open, b)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	for _, b := range open {
		if _, err := tx.ExecContext(t.Context(), "UPDATE event_batches SET settled_at = ?, report_event_ids = '[]', last_error = '' WHERE id = ?", now, b.id); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(t.Context(), "UPDATE event_subscriptions SET consumed_seq = MAX(consumed_seq, ?) WHERE id = ?", b.lastSeq, subscriptionID); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

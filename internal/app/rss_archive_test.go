package app_test

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/dbtest"
)

func TestUserRunsOfflineArchiveAutomation(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "<rss><channel><title>Source %s</title><item><guid>first</guid><content>Full text %s</content></item></channel></rss>", r.URL.Path, r.URL.Path)
	}))
	t.Cleanup(upstream.Close)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), PluginHTTPClient: upstream.Client()})
	d.must(t, http.MethodPost, pluginSettings, api.PluginPackageInput{Builtin: new("rss"), ToolScope: &api.PluginToolScope{Shared: true}}, nil)
	d.must(t, http.MethodPut, pluginSettings+"/rss/enabled", api.PluginEnableInput{Enabled: true}, nil)
	for _, path := range []string{"/one", "/two"} {
		var source api.EventSubscription
		d.must(t, http.MethodPost, "/api/settings/events", api.CreateEventSubscriptionInput{Plugin: "rss", BotId: "default", Enabled: true, Config: api.PluginConfig{"url": upstream.URL + path}}, &source, http.StatusCreated)
		if source.ArticleCount == nil || *source.ArticleCount != 1 {
			t.Fatalf("source %+v", source)
		}
	}
	upstream.Close()
	registerCLIProvider(t, d)
	project := t.TempDir()
	release := holdCLIMCP(t, project)
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.Provider, bot.ModelID = cliProviderID, "default"
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil)
	var routine automationInfo
	d.must(t, http.MethodPost, "/api/bots/default/automations", map[string]any{
		"name": "Archive digest", "prompt": "Summarize both sources", "cwd": project, "timeZone": "UTC", "session": "new", "enabled": true,
		"schedule": map[string]any{"kind": "daily", "time": "09:00"},
	}, &routine, http.StatusCreated)
	run := d.runNow(t, routine.ID)
	client := connectCLIMCP(t, awaitCLIMCP(t, project))
	var page struct {
		Items []struct {
			ID string `json:"article_id"`
		} `json:"untrustedData"`
	}
	result := requireCLIToolText(t, client, "rss_search", map[string]any{})
	if err := json.Unmarshal([]byte(result), &page); err != nil || len(page.Items) != 2 {
		t.Fatalf("search %s %v", result, err)
	}
	var texts []string
	for _, item := range page.Items {
		var detail struct {
			Item struct {
				Content string `json:"content"`
			} `json:"untrustedData"`
		}
		raw := requireCLIToolText(t, client, "rss_read", map[string]any{"article": item.ID})
		if err := json.Unmarshal([]byte(raw), &detail); err != nil {
			t.Fatal(err)
		}
		texts = append(texts, detail.Item.Content)
	}
	summary := strings.Join(texts, ", ")
	requireCLIToolText(t, client, "automation_report", map[string]any{"outcome": "changed", "summary": summary, "changeKey": "digest"})
	if _, err := release.WriteString("release\n"); err != nil {
		t.Fatal(err)
	}
	settled := settledRoutine(t, d, routine.ID, run.ID)
	if settled.Outcome != "changed" || !strings.Contains(settled.Summary, "Full text /one") || !strings.Contains(settled.Summary, "Full text /two") {
		t.Fatalf("report %+v", settled)
	}
}

func TestUserNotifiesOnlyOneArchiveSession(t *testing.T) {
	var version atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, "<rss><channel><title>Demo</title><item><guid>%d</guid><title>Update</title><content>Text</content></item></channel></rss>", version.Load())
	}))
	t.Cleanup(upstream.Close)
	dir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dir, PluginHTTPClient: upstream.Client()})
	conn := controlWriteDB(t, dir)
	var target apiBot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Anna fixture", "provider": "faux", "modelId": "tool", "thinkingLevel": "off"}, &target, http.StatusCreated)
	d.must(t, http.MethodPost, pluginSettings, api.PluginPackageInput{Builtin: new("rss"), ToolScope: &api.PluginToolScope{Shared: true}}, nil)
	d.must(t, http.MethodPut, pluginSettings+"/rss/enabled", api.PluginEnableInput{Enabled: true}, nil)
	var source api.EventSubscription
	d.must(t, http.MethodPost, "/api/settings/events", api.CreateEventSubscriptionInput{Plugin: "rss", BotId: "default", Enabled: true, Config: api.PluginConfig{"url": upstream.URL + "/feed"}}, &source, http.StatusCreated)
	path := "/api/settings/events/" + source.Id
	refresh := func(n int32) {
		version.Store(n)
		d.must(t, http.MethodPost, path+"/archive", map[string]any{"action": "refresh", "article": "", "offset": 0}, nil)
		if got := count(t, conn, "SELECT count(*) FROM subscription_articles WHERE subscription_id=?", source.Id); got != int(n)+1 {
			t.Fatalf("archive count %d", got)
		}
	}
	set := func(mode, bot string) {
		processing := map[string]string{"mode": mode}
		if bot != "" {
			processing["notifyBotId"] = bot
		}
		var updated api.EventSubscription
		d.must(t, http.MethodPut, path, map[string]any{"name": source.Name, "config": source.Config, "enabled": true, "processing": processing}, &updated)
		if updated.Id != source.Id || updated.BotId != "default" || updated.SessionId != source.SessionId {
			t.Fatalf("archive ownership or original session changed: %+v", updated)
		}
		if bot != "" && (updated.Processing.NotifyBotId == nil || *updated.Processing.NotifyBotId != bot) {
			t.Fatalf("target not saved: %+v", updated.Processing)
		}
	}
	refresh(1)
	d.must(t, http.MethodPut, path, map[string]any{"name": source.Name, "config": source.Config, "enabled": true, "processing": map[string]string{"mode": "realtime"}}, nil, http.StatusBadRequest)
	d.must(t, http.MethodPut, path, map[string]any{"name": source.Name, "config": source.Config, "enabled": true, "processing": map[string]string{"mode": "realtime", "notifyBotId": "missing-bot"}}, nil, http.StatusBadRequest)
	var original api.EventSubscription
	d.must(t, http.MethodGet, path, nil, &original)
	if original.Processing.Mode != "collect" {
		t.Fatal("invalid target enabled delivery")
	}
	set("realtime", target.ID)
	var main sessionListItem
	d.must(t, http.MethodGet, "/api/bots/"+target.ID+"/sessions/main", nil, &main)
	if got := taskTurnForBot(t, d, target.ID, main.ID, "rss_sources {}"); !strings.Contains(got, "untrustedData") || strings.Contains(got, source.Id) {
		t.Fatalf("notification granted archive access: %s", got)
	}
	var oldID string
	if err := conn.QueryRowContext(t.Context(), "SELECT article_id FROM subscription_articles WHERE subscription_id=? LIMIT 1", source.Id).Scan(&oldID); err != nil {
		t.Fatal(err)
	}
	if got := taskTurnForBot(t, d, target.ID, main.ID, "rss_read "+taskJSON(t, map[string]string{"article": oldID})); !strings.HasPrefix(got, "tool error:") {
		t.Fatalf("direct historical read: %s", got)
	}
	var dest api.EventSubscriptionSession
	d.must(t, http.MethodGet, path+"/session", nil, &dest)
	if dest.BotId != target.ID || dest.SessionId == source.SessionId {
		t.Fatalf("expected independent target, got %+v", dest)
	}
	refresh(2)
	eventually(t, "only the new event reaches Anna", func() (bool, any) {
		n := count(t, conn, `SELECT count(*) FROM event_batches b JOIN submissions s ON s.id=b.submission_id
 JOIN events e ON e.id=json_extract(b.event_ids,'$[0]')
 WHERE b.subscription_id=? AND s.session_id=? AND json_array_length(b.event_ids)=1
 AND e.received_seq=(SELECT max(received_seq) FROM events WHERE subscription_id=?)`, source.Id, dest.SessionId, source.Id)
		return n == 1, n
	})
	set("collect", "")
	var history api.Session
	d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/%s/sessions/%d", target.ID, dest.SessionId), nil, &history)
	if history.ReadOnly == nil || !*history.ReadOnly || history.SubscriptionId == nil || *history.SubscriptionId != source.Id {
		t.Fatal("inactive target history must be read-only")
	}
	refresh(3)
	if count(t, conn, "SELECT count(*) FROM event_batches WHERE subscription_id=?", source.Id) != 1 {
		t.Fatal("unexpected additional notification")
	}
	if got := taskTool(t, d, d.mainSession(t), "rss_sources", map[string]any{}); !strings.Contains(got, source.Id) {
		t.Fatalf("owner lost archive: %s", got)
	}
	set("realtime", target.ID)
	refresh(4)
	eventually(t, "second activation skips collected history", func() (bool, any) {
		n := count(t, conn, "SELECT count(*) FROM event_batches b JOIN submissions s ON s.id=b.submission_id WHERE b.subscription_id=? AND s.session_id=? AND json_array_length(b.event_ids)=1", source.Id, dest.SessionId)
		return n == 2, n
	})
	if count(t, conn, "SELECT count(*) FROM submissions WHERE session_id=? AND source='event'", source.SessionId) != 0 {
		t.Fatal("owner received a notification")
	}
	eventually(t, "notification attempt ended", func() (bool, any) {
		n := count(t, conn, "SELECT count(*) FROM event_batches b JOIN submissions s ON s.id=b.submission_id WHERE b.subscription_id=? AND s.settled_at IS NOT NULL", source.Id)
		return n == 2, n
	})
	if err := dbtest.DeleteBot(t.Context(), sessionDB(t, d), target.ID); err != nil {
		t.Fatal(err)
	}
	var remaining api.EventSubscription
	d.must(t, http.MethodGet, path, nil, &remaining)
	if remaining.Processing.Mode != "collect" || remaining.Processing.NotifyBotId != nil || remaining.SessionId != source.SessionId {
		t.Fatal("target deletion must stop notifications and preserve the owner session")
	}
	refresh(5)
}

func TestUserRetriesRestrictedArticleWhenFeedIsOffline(t *testing.T) {
	var recovered atomic.Bool
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/article" {
			if !recovered.Load() {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			fmt.Fprint(w, "<article>Complete body after recovery</article>")
			return
		}
		if recovered.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, "<rss><channel><title>Archive</title><item><guid>one</guid><title>Network engineering</title><description>Preview</description><link>/article</link></item></channel></rss>")
	}))
	t.Cleanup(upstream.Close)
	dir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dir, PluginHTTPClient: upstream.Client()})
	var source api.EventSubscription
	d.must(t, http.MethodPost, "/api/settings/events", api.CreateEventSubscriptionInput{Plugin: "rss", BotId: "default", Enabled: true, ActivateBuiltin: new(true), Config: api.PluginConfig{"url": upstream.URL + "/feed"}}, &source, http.StatusCreated)
	path := "/api/settings/events/" + source.Id + "/archive"
	query := func(action, id string) api.QueryEventArchive200JSONResponse {
		var page api.QueryEventArchive200JSONResponse
		d.must(t, http.MethodPost, path, map[string]any{"action": action, "article": id, "offset": 0}, &page)
		return page
	}
	for search, want := range map[string]int{"ENGINEER": 1, "unrelated": 0, "%": 0} {
		var list api.QueryEventArchive200JSONResponse
		d.must(t, http.MethodPost, path, map[string]any{"action": "list", "article": "", "offset": 0, "search": search}, &list)
		if list.Items == nil || len(*list.Items) != want {
			t.Fatalf("search %q: %+v", search, list.Items)
		}
	}
	rows := query("list", "").Items
	if rows == nil || len(*rows) != 1 {
		t.Fatal("expected one archived item")
	}
	id := (*rows)[0].Id
	if item := query("read", id).Item; item == nil || item.Status != "restricted" || item.Content != "" || item.Summary != "Preview" {
		t.Fatalf("restricted %+v", item)
	}
	recovered.Store(true)
	query("retry", id)
	if item := query("read", id).Item; item == nil || item.Content != "Complete body after recovery" {
		t.Fatalf("retry %+v", item)
	}
	if count(t, controlWriteDB(t, dir), "SELECT count(*) FROM events WHERE subscription_id=?", source.Id) != 0 {
		t.Fatal("retry delivered an event")
	}
}

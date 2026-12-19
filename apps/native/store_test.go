package main

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
	"github.com/recally-io/dex/internal/server"
)

func startNativeDex(t *testing.T, token string) *app.App {
	t.Helper()
	return startNativeDexInDir(t, token, t.TempDir())
}

func startNativeDexInDir(t *testing.T, token, dir string) *app.App {
	t.Helper()
	home := t.TempDir()
	dex, err := app.Start(t.Context(), app.Config{
		DataDir: dir, Home: home, ToolEnv: map[string]string{"HOME": home, "PATH": os.Getenv("PATH"), "DEX_DATA_DIR": dir},
		Token: token, FakeModel: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := dex.Close(); err != nil {
			t.Error(err)
		}
	})
	return dex
}

func setNativeTestModel(t *testing.T, client *workspaceClient, model string) {
	t.Helper()
	var bot api.Bot
	if err := client.doJSON(t.Context(), http.MethodGet, "/api/bots/default", nil, &bot); err != nil {
		t.Fatal(err)
	}
	bot.Provider, bot.ModelID, bot.ThinkingLevel = "faux", model, "off"
	if err := client.doJSON(t.Context(), http.MethodPut, "/api/bots/default", bot, nil); err != nil {
		t.Fatal(err)
	}
}

func TestUserKeepsVisitOrderAndSeparatesWorkspaces(t *testing.T) {
	t.Parallel()
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		// Given visits in a workspace, one with a live Board title and the current Session.
		visits := newRecentVisits(cx, "local")
		for id := int64(1); id <= 22; id++ {
			visits.record(recentVisit{sessionKey{"dex", id}, "Old title", id}, false)
		}
		board := &api.BoardAttention{Recent: []api.BoardRecentSession{{BotId: "dex", Id: 20, Title: "Live title"}}}
		// When the Owner reopens a visit, renames a second, and removes a third.
		visits.record(recentVisit{sessionKey{"dex", 6}, "Reopened", 23}, false)
		visits.record(recentVisit{sessionKey{"dex", 21}, "Renamed", 24}, true)
		visits.remove(sessionKey{"dex", 19})
		// Then reload preserves visit order and current and removed entries are not shown.
		reloaded := newRecentVisits(cx, "local").rows.Get()
		view := sessionActivity(board, nil, 25, reloaded, sessionKey{"dex", 6})
		if len(reloaded) != 19 || len(view.recent) != 5 || view.recent[0].ID != 22 || view.recent[1].Title != "Renamed" || view.recent[2].Title != "Live title" || view.recent[3].ID != 18 {
			t.Errorf("visible visits = %+v; persisted count = %d", view.recent, len(reloaded))
		}
		if rows := newRecentVisits(cx, "https://other.example").rows.Get(); len(rows) != 0 {
			t.Errorf("other workspace sees %+v", rows)
		}
		visits.put(nil)
		if rows := newRecentVisits(cx, "local").rows.Get(); len(rows) != 0 {
			t.Errorf("clear left %+v", rows)
		}
		return core.View{}
	})
}

func TestUserGetsLiveAttentionWithoutWebStatusMessages(t *testing.T) {
	// The widget test host is process-wide.
	const token = "native-test-token"
	// Given a signed-in workspace with a question already open.
	dex := startNativeDex(t, token)
	var rotated atomic.Bool
	rotatedAPI := server.New(server.Config{Token: "replacement-token"})
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rotated.Load() {
			rotatedAPI.ServeHTTP(w, r)
			return
		}
		dex.Handler().ServeHTTP(w, r)
	}))
	t.Cleanup(remote.Close)
	client := &workspaceClient{origin: remote.URL, token: token}
	setNativeTestModel(t, client, "tool")
	newQuestion := func(text string) int64 {
		t.Helper()
		var session api.Session
		if err := client.doJSON(t.Context(), http.MethodPost, "/api/bots/default/sessions", nil, &session); err != nil {
			t.Fatal(err)
		}
		if err := client.SendMessage(t.Context(), "default", session.Id, api.MessageInput{
			Id: uuid.NewV7().String(), Text: fmt.Sprintf(`ask_user {"question":%q,"options":["Yes","No"]}`, text),
		}); err != nil {
			t.Fatal(err)
		}
		return session.Id
	}
	first := newQuestion("Already open")
	ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
	defer stop()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		attention, err := client.GetBoardAttention(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(attention.Sessions) == 1 && attention.Sessions[0].Id == first && attention.Sessions[0].Question != nil && !attention.Sessions[0].Busy {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("the first question did not open: %+v", attention)
		case <-tick.C:
		}
	}
	native := startMacDesktop(t, root, nsgotest.Storage(map[string]string{savedOriginKey: remote.URL}),
		nsgotest.Secrets(map[string]string{tokenAccount(remote.URL): token}), nsgotest.Widgets(true), nsgotest.Size(1120, 760))
	native.WaitFor("id:workspace-shell", 15*time.Second)
	native.WaitUntil(15*time.Second, func() bool { return native.Badge == 1 })
	native.ChooseMenu("Dex", "Settings…")
	native.WaitFor("id:route-header >> text:Settings", 10*time.Second)
	native.WaitFor("id:dex-workspace", 10*time.Second)
	if len(native.Notifications) != 0 {
		t.Fatal("the app notified for a question already open at launch")
	}
	link := statusLink(remote.URL, sessionPathForNotice(first))
	if entries := native.Widgets()["dex_status"]; len(entries) != 1 || entries[0].URL != link {
		t.Fatalf("widget entries = %+v; want link %q", entries, link)
	}

	// When the engine opens another question, the native stream updates the OS.
	second := newQuestion("New question")
	native.WaitUntil(15*time.Second, func() bool { return native.Badge == 2 && len(native.Notifications) == 1 })
	notification := native.Notifications[0]
	_, route, ok := parseNotificationID(notification.ID)
	if !ok || route != sessionPathForNotice(second) || notification.Body != "New question" {
		t.Fatalf("notification = %+v, route = %q", notification, route)
	}
	native.Emit("id:dex-workspace", "hostMessage", `{"op":"status","working":0,"attention":0,"route":"/board"}`)
	if entries := native.Widgets()["dex_status"]; len(entries) != 1 || entries[0].URL == statusLink(remote.URL, "/board") {
		t.Fatalf("a WebView message changed the native widget: %+v", entries)
	}
	native.Emit("id:dex-workspace", "hostMessage", `{"op":"badge","count":9}`)
	native.Emit("id:dex-workspace", "hostMessage", `{"op":"notify","kind":"ask","botId":"default","sessionSeg":"main","itemId":"duplicate","title":"Duplicate"}`)
	if native.Badge != 2 || len(native.Notifications) != 1 {
		t.Fatal("the full WebView also wrote the native badge or question notification")
	}

	// When the saved token stops working, the app returns to native sign-in.
	rotated.Store(true)
	remote.CloseClientConnections()
	native.WaitFor("id:server-token", 15*time.Second)
	if native.Exists("id:dex-workspace") || native.Badge != 0 || native.Find("id:server-address").Text != remote.URL {
		t.Fatal("expiry must close the workspace, clear the badge, and retain the server address")
	}
	if !native.Find("id:server-token").Input.Masked {
		t.Fatal("the native token field must mask the credential")
	}
}

func sessionPathForNotice(id int64) string { return "/b/default/s/" + strconv.FormatInt(id, 10) }

func TestUserSeesBotAttentionInTheLocalWorkspace(t *testing.T) {
	t.Parallel()
	dex := startNativeDex(t, "")
	client := &workspaceClient{origin: localWorkspaceTarget, local: dex.Handler()}
	setNativeTestModel(t, client, "tool")
	session, err := client.GetMainSession(t.Context(), "default")
	if err != nil {
		t.Fatal(err)
	}

	var sessionChanges int
	native := startMacDesktop(t, func(cx *core.Scope) core.Node {
		host := workspaceHost{target: localWorkspaceTarget}
		var notices nativeNotifications
		store := startWorkspaceStore(cx, client, &host, &notices, func() { t.Error("local workspace requested sign-in") })
		store.listen(cx, "sessions", func() { sessionChanges++ })
		return core.Text{ContentFunc: func() string {
			if !store.connected.Get() {
				return "Connecting"
			}
			for _, bot := range store.bots.Get() {
				if bot.ID == "default" {
					return "Default Bot: " + cmp.Or(store.botStatus(bot), "idle")
				}
			}
			return "Loading"
		}}
	})
	native.WaitFor("text:Default Bot: idle", 15*time.Second)
	initialChanges := sessionChanges
	const questionText = "Use the notes?"
	if err := client.SendMessage(t.Context(), "default", session.Id, api.MessageInput{
		Id: uuid.NewV7().String(), Text: fmt.Sprintf(`ask_user {"question":%q,"options":["Yes","No"]}`, questionText),
	}); err != nil {
		t.Fatal(err)
	}
	native.WaitFor("text:Default Bot: needs", 15*time.Second)
	native.WaitUntil(15*time.Second, func() bool { return sessionChanges > initialChanges })
	updated, err := client.GetSession(t.Context(), "default", session.Id)
	if err != nil || updated.Question == nil || updated.Question.Text != questionText {
		t.Fatalf("session details did not contain the open question: %+v, %v", updated.Question, err)
	}
}

func TestUserRecoversWhenInitialBotListFails(t *testing.T) {
	t.Parallel()
	// Given a workspace server whose first Bot list request fails transiently.
	dex := startNativeDex(t, "")
	var botCalls atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/bots" && botCalls.Add(1) == 1 {
			http.Error(w, "temporary overload", http.StatusServiceUnavailable)
			return
		}
		dex.Handler().ServeHTTP(w, r)
	}))
	t.Cleanup(func() { remote.CloseClientConnections(); remote.Close() })
	client := &workspaceClient{origin: remote.URL}

	// When the desktop workspace opens, then the store retries and mounts the canvas.
	app := desktopTestWorkspace(t, client)
	app.WaitFor(workspaceView, 10*time.Second)
	app.WaitFor("id:desktop-sidebar >> text:Dex", 10*time.Second)
	if botCalls.Load() < 2 {
		t.Fatalf("bot list calls = %d, want at least 2 after the initial failure", botCalls.Load())
	}
}

func TestAttentionForBotCountsTaskAttention(t *testing.T) {
	t.Parallel()
	taskAttention := []api.BoardAttentionTaskReview{
		{Key: "T-11", Title: "Stalled job", AssigneeBotId: "coder"},
		{Key: "T-12", Title: "Other bot job", AssigneeBotId: "default"},
	}
	board := &api.BoardAttention{
		TaskAttention: &taskAttention,
	}
	if count, _ := attentionForBot(board, ""); count != 2 {
		t.Fatalf("total attention = %d, want 2", count)
	}
	if count, _ := attentionForBot(board, "coder"); count != 1 {
		t.Fatalf("coder attention = %d, want 1", count)
	}
	if count, _ := attentionForBot(board, "default"); count != 1 {
		t.Fatalf("default attention = %d, want 1", count)
	}
	if count, _ := attentionForBot(board, "other"); count != 0 {
		t.Fatalf("other attention = %d, want 0", count)
	}
}

func TestUserSeesBotStatusOnlyFromMainSession(t *testing.T) {
	t.Parallel()
	now := int64(10 * time.Minute / time.Millisecond)
	stalledAt := now - 1
	question := &api.BoardAttentionQuestion{Id: "ask", Text: "Which one?", Options: []string{"Yes", "No"}}
	taskAttention := []api.BoardAttentionTaskReview{{Key: "T-1", Title: "Review", AssigneeBotId: "idle"}}
	board := &api.BoardAttention{
		Sessions: []api.BoardAttentionSession{
			// Main idle: the active child never lights the Bot dot.
			{BotId: "idle", Id: 2, Title: "Child", State: api.BoardAttentionSessionStateRunning, Busy: true},
			{BotId: "running", Id: 10, Title: "Main", Main: true, State: api.BoardAttentionSessionStateRunning, Busy: true},
			{BotId: "queued", Id: 20, Title: "Main", Main: true, State: api.BoardAttentionSessionStateQueued},
			{BotId: "waiting", Id: 30, Title: "Main", Main: true, State: api.BoardAttentionSessionStateAttention},
			{BotId: "asked", Id: 40, Title: "Main", Main: true, State: api.BoardAttentionSessionStateRunning, Busy: true, Question: question},
			{BotId: "stalled", Id: 50, Title: "Main", Main: true, State: api.BoardAttentionSessionStateRunning, Busy: true, StalledAt: &stalledAt},
			{BotId: "offline", Id: 60, Title: "Main", Main: true, State: api.BoardAttentionSessionStateOffline, Busy: true},
		},
		TaskAttention: &taskAttention,
		Automations:   []api.BoardAttentionAutomation{{Id: "auto", BotId: "idle", Name: "Daily", Setup: true}},
		Results:       []api.AutomationResultSummary{{BotId: "idle"}},
	}
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		store := &workspaceStore{
			attention: core.NewSignal(cx, board),
			now:       func() int64 { return now },
		}
		for _, check := range []struct {
			bot  api.Bot
			want string
		}{
			{api.Bot{ID: "idle", Activity: &api.BotActivity{ActiveSessions: 1}}, ""},
			{api.Bot{ID: "running"}, "working"},
			{api.Bot{ID: "queued"}, "working"},
			{api.Bot{ID: "waiting"}, "needs"},
			{api.Bot{ID: "asked"}, "needs"},
			{api.Bot{ID: "stalled"}, "needs"},
			{api.Bot{ID: "offline"}, ""},
			{api.Bot{ID: "other"}, ""},
		} {
			if got := store.botStatus(check.bot); got != check.want {
				t.Errorf("%s bot status = %q, want %q", check.bot.ID, got, check.want)
			}
		}
		return core.View{}
	})
}

func TestQuestionNotificationTitleIncludesTaskKeyAndBotName(t *testing.T) {
	t.Parallel()
	bots := []api.Bot{
		{ID: "default", Name: "Dex"},
		{ID: "coder", Name: "Coder Bot"},
	}
	taskKey := "T-42"
	if got := questionNotificationTitle("Dex: Question for you", api.BoardAttentionSession{
		Id: 9, BotId: "coder", Main: false, TaskKey: &taskKey,
	}, bots); got != "Dex: Question for you · T-42 · Coder Bot" {
		t.Fatalf("child task title = %q", got)
	}
	if got := questionNotificationTitle("Dex: Question for you", api.BoardAttentionSession{
		Id: 9, BotId: "coder", Main: false,
	}, bots); got != "Dex: Question for you · Coder Bot" {
		t.Fatalf("child bot-only title = %q", got)
	}
	if got := questionNotificationTitle("Dex: Question for you", api.BoardAttentionSession{
		Id: 1, BotId: "default", Main: true,
	}, bots); got != "Dex: Question for you" {
		t.Fatalf("main session title = %q", got)
	}
}

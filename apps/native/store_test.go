package main

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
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

func TestUserKeepsAnIdleSidebarRowThroughTheSevenDayBoundary(t *testing.T) {
	t.Parallel()
	// Given cached Board data, including an old Owner wait and the open Session.
	now := time.Date(2026, time.December, 11, 12, 0, 0, 0, time.UTC).UnixMilli()
	cutoff := now - (7 * 24 * time.Hour).Milliseconds()
	attention := &api.BoardAttention{
		Sessions: []api.BoardAttentionSession{{Id: 1, BotId: "default", State: api.BoardAttentionSessionStateAttention}},
		Recent: []api.BoardRecentSession{
			{Id: 1, BotId: "default", Title: "Waiting", UpdatedAt: cutoff - 1},
			{Id: 4, BotId: "default", Title: "Expired", UpdatedAt: cutoff - 1},
			{Id: 2, BotId: "default", Title: "At boundary", UpdatedAt: cutoff},
			{Id: 3, BotId: "default", Title: "One millisecond newer", UpdatedAt: cutoff + 1},
		},
	}
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		s := workspaceShell{
			store:           &workspaceStore{attention: core.NewSignal(cx, attention)},
			chatSessionMain: core.NewSignal(cx, new(false)),
			chatSessionName: core.NewSignal(cx, "Current"),
		}
		route := nativeRoute{kind: routeChat, botID: "default", sessionID: 4}

		// When the clock advances without a new Board response, then only idle rows expire.
		for _, tc := range []struct {
			clock int64
			want  []sidebarSession
		}{
			{now, []sidebarSession{{1, "Waiting", api.SessionActivityStateAttention}, {3, "One millisecond newer", api.SessionActivityStateIdle}, {2, "At boundary", api.SessionActivityStateIdle}, {4, "Current", ""}}},
			{now + 1, []sidebarSession{{1, "Waiting", api.SessionActivityStateAttention}, {3, "One millisecond newer", api.SessionActivityStateIdle}, {4, "Current", ""}}},
		} {
			s.store.now = func() int64 { return tc.clock }
			if rows := s.sidebarSessions("default", route); !slices.Equal(rows, tc.want) {
				t.Errorf("sidebar at %d = %+v, want %+v", tc.clock, rows, tc.want)
			}
		}
		return core.View{}
	})
}

func TestUserCanOpenAnACPWaitFromTheWorkspaceStatus(t *testing.T) {
	t.Parallel()
	// Given an ACP interaction with no Question, when status is shown,
	// then the badge counts it and the status opens the right session.
	board := &api.BoardAttention{Sessions: []api.BoardAttentionSession{{
		Id: 42, BotId: "coder", Title: "Task", State: api.BoardAttentionSessionStateAttention, Busy: true,
	}}}
	if got := workspaceStatusOf(board, nil); got.Attention != 1 || got.Route != "/b/coder/s/42" {
		t.Fatalf("workspace status = %+v, want one item at /b/coder/s/42", got)
	}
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

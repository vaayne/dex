package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/server"
)

func startNativeTestHTTP(t *testing.T) *workspaceClient {
	t.Helper()
	dex := startNativeDex(t, "")
	remote := httptest.NewServer(dex.Handler())
	t.Cleanup(func() { remote.CloseClientConnections(); remote.Close() })
	return &workspaceClient{origin: remote.URL}
}

func desktopTestWorkspace(t *testing.T, client *workspaceClient) *nsgotest.App {
	t.Helper()
	app := startMacDesktop(t, root, nsgotest.Storage(map[string]string{savedOriginKey: client.origin}), nsgotest.Secrets(map[string]string{tokenAccount(client.origin): client.token}), nsgotest.Size(1120, 760))
	app.WaitFor("id:workspace-shell", 15*time.Second)
	return app
}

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
	thinReady(native)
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
	if native.Badge != 9 || len(native.Notifications) != 1 {
		t.Fatal("the ready pane must update the badge without duplicating a native notification")
	}

	native.Emit(workspaceView, "hostMessage", `{"op":"notify","kind":"notice","botId":"default","sessionSeg":"main","itemId":"notice","title":"Dex","body":"Ready"}`)
	if len(native.Notifications) != 2 || native.Notifications[1].Body != "Ready" {
		t.Fatalf("the ready workspace did not send its notice: %+v", native.Notifications)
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

func TestUserGetsOnlyNewMainNoticesWithoutWebChat(t *testing.T) {
	dex := startNativeDex(t, "")
	initial := make(chan api.NotificationsEvent, 1)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/events") {
			w = noticeStreamObserver{ResponseWriter: w, initial: initial}
		}
		dex.Handler().ServeHTTP(w, r)
	}))
	t.Cleanup(func() { remote.CloseClientConnections(); remote.Close() })
	client := &workspaceClient{origin: remote.URL}
	setNativeTestModel(t, client, "tool")
	session, err := client.GetMainSession(t.Context(), "default")
	if err != nil {
		t.Fatal(err)
	}
	send := func(prompt string) {
		t.Helper()
		if err := client.SendMessage(t.Context(), "default", session.Id, api.MessageInput{
			Id: uuid.NewV7().String(), Text: prompt,
		}); err != nil {
			t.Fatal(err)
		}
	}
	send(`notify_user {"content":"Historical notice"}`)
	dir := t.TempDir()
	started, release := filepath.Join(dir, "started"), filepath.Join(dir, "release")
	gate := fmt.Sprintf("touch '%s' && until test -f '%s'; do sleep 0.02; done", started, release)
	send(fmt.Sprintf(`bash {"command":%q}`, gate))
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0600) })
	deadline := time.After(15 * time.Second)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		select {
		case <-deadline:
			t.Fatal("the Main session did not start the gated tool")
		case <-tick.C:
		}
	}

	native := desktopTestWorkspace(t, client)
	var snapshot api.NotificationsEvent
	native.WaitUntil(15*time.Second, func() bool {
		select {
		case snapshot = <-initial:
			return true
		default:
			return false
		}
	})
	if len(snapshot.Notifications) != 1 || snapshot.Notifications[0].Text != "Historical notice" {
		t.Fatalf("initial notices = %+v", snapshot.Notifications)
	}
	thinReady(native)
	send(`notify_user {"content":"Live notice"}`)
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	native.WaitUntil(15*time.Second, func() bool {
		return len(native.Notifications) > 0 && native.Notifications[len(native.Notifications)-1].Body == "Live notice"
	})
	if len(native.Notifications) != 1 {
		t.Fatalf("expected only the live notice, got %+v", native.Notifications)
	}
	original := native.Notifications[0]
	itemID := strings.SplitN(original.ID, ":", 6)[5]
	native.Emit(workspaceView, "hostMessage", fmt.Sprintf(
		`{"op":"notify","kind":"notice","botId":"default","sessionSeg":"main","itemId":%q,"title":"Dex","body":"Duplicate delivery"}`, itemID))
	if len(native.Notifications) != 1 || native.Notifications[0].Body != original.Body {
		t.Fatalf("Web delivery repeated the notice: %+v", native.Notifications)
	}
}

type noticeStreamObserver struct {
	http.ResponseWriter
	initial chan<- api.NotificationsEvent
}

func (w noticeStreamObserver) Flush() { w.ResponseWriter.(http.Flusher).Flush() }

func (w noticeStreamObserver) Write(data []byte) (int, error) {
	if raw, ok := bytes.CutPrefix(data, []byte("event: notifications\ndata: ")); ok {
		var event api.NotificationsEvent
		if json.Unmarshal(raw, &event) == nil && event.Initial {
			select {
			case w.initial <- event:
			default:
			}
		}
	}
	return w.ResponseWriter.Write(data)
}

func sessionPathForNotice(id int64) string { return "/b/default/s/" + strconv.FormatInt(id, 10) }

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

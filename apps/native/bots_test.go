package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"
	"uuid"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/engine"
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

func TestUserCreatesABotAndOpensItsSessions(t *testing.T) {
	t.Parallel()
	client := startNativeTestHTTP(t)
	defaults := api.Bot{Name: "Dex", Provider: "faux", ModelID: "think", ThinkingLevel: "high"}
	defaults.Workdir.Path = t.TempDir()
	if err := client.doJSON(t.Context(), http.MethodPut, "/api/bots/default", defaults, nil); err != nil {
		t.Fatal(err)
	}
	app := desktopTestWorkspace(t, client)
	app.WaitFor("id:desktop-sidebar >> text:Dex", 15*time.Second)
	app.AccessibilityAction("id:create-bot", core.ActionActivate)
	app.WaitFor("id:bot-name", 10*time.Second)
	app.Type("id:bot-name", "Native Workshop")
	app.Type("id:bot-instructions", "Write concise notes.")
	app.Press("id:submit-bot")
	app.WaitFor("id:route-header >> text:Native Workshop", 15*time.Second)
	bots, err := client.ListBots(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var created api.Bot
	for _, bot := range bots {
		if bot.Name == "Native Workshop" {
			created = bot
		}
	}
	if created.ModelID != defaults.ModelID || created.ThinkingLevel != defaults.ThinkingLevel || created.Workdir != defaults.Workdir {
		t.Fatalf("new Bot did not copy model and workdir: %+v", created)
	}
	if created.ID == "" || created.Instructions != "Write concise notes." || created.MainInstructions != "" || created.WorkInstructions != "" {
		t.Fatalf("created Bot = %q, instructions = %q", created.ID, created.Instructions)
	}
	var extra api.Session
	if err := client.doJSON(t.Context(), http.MethodPost, botPath(created.ID)+"/sessions", nil, &extra); err != nil {
		t.Fatal(err)
	}
	if err := client.SendMessage(t.Context(), created.ID, extra.Id, api.MessageInput{Id: uuid.NewV7().String(), Text: "Draft a workshop recap"}); err != nil {
		t.Fatal(err)
	}
	app.WaitUntil(15*time.Second, func() bool {
		updated, err := client.GetSession(t.Context(), created.ID, extra.Id)
		if err != nil || updated.Busy || updated.Title == "" {
			return false
		}
		extra = updated
		return true
	})
	// Given newer work in the same Bot, the older history row is below it.
	var newer api.Session
	if err := client.doJSON(t.Context(), http.MethodPost, botPath(created.ID)+"/sessions", nil, &newer); err != nil {
		t.Fatal(err)
	}
	if err := client.SendMessage(t.Context(), created.ID, newer.Id, api.MessageInput{Id: uuid.NewV7().String(), Text: "Newer workshop work"}); err != nil {
		t.Fatal(err)
	}
	// Collapse the desktop sidebar to inspect the header status pill, and verify sidebar has no standalone bot-row sessions.
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	app.WaitFor(`label:"Sessions: 2 unread"`, 15*time.Second)
	if app.Exists("id:desktop-sidebar >> id:sidebar-session-" + strconv.FormatInt(extra.Id, 10)) {
		t.Fatal("sidebar shows the Session instead of only its Bot")
	}
	app.Press("id:open-activity")
	app.WaitFor("text:Newer workshop work", 15*time.Second)
	app.Press("id:all-sessions")
	app.WaitFor("id:sessions-view", 15*time.Second)
	app.WaitFor("id:sessions-view >> text:Main Chat >> nth=0", 15*time.Second)
	app.WaitFor("id:sessions-view >> text:"+extra.Title, 15*time.Second)
	actions := "id:session-actions-" + strconv.FormatInt(extra.Id, 10)
	// When the Owner opens older work from history, All sessions still lists it.
	app.Press("id:sessions-view >> text:" + extra.Title)
	app.WaitForGone("id:sessions-view", 10*time.Second)
	app.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(app)
	extraPath := "/b/" + created.ID + "/s/" + strconv.FormatInt(extra.Id, 10)
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-navigate", strconv.Quote(extraPath)) })
	embeddedRoute(app, extraPath)
	app.Press("id:open-activity")
	app.WaitFor("id:overlay-sessions-recent", 10*time.Second)
	app.Press("id:all-sessions")
	app.WaitFor(actions, 10*time.Second)
	app.Press(actions)
	app.Press("text:Fork session")
	app.WaitForGone("id:sessions-view", 15*time.Second)
	app.WaitUntil(15*time.Second, func() bool {
		sessions, err := loadJSON[api.SessionList](t.Context(), client, botPath(created.ID)+"/sessions")
		if err != nil {
			return false
		}
		for _, fork := range sessions.Sessions {
			if fork.Title == extra.Title+" (fork)" {
				return webCommand(app, "dex-native-navigate", strconv.Quote("/b/"+created.ID+"/s/"+strconv.FormatInt(fork.Id, 10)))
			}
		}
		return false
	})
	// When the Owner approves deletion from the default Bot, the open native pane
	// no longer points to a Bot that has disappeared from the list.
	setNativeTestModel(t, client, "tool")
	main, err := client.GetMainSession(t.Context(), "default")
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SendMessage(t.Context(), "default", main.Id, api.MessageInput{
		Id: uuid.NewV7().String(), Text: `bot_delete {"bot":"Native Workshop","reason":"Finished the workshop"}`,
	}); err != nil {
		t.Fatal(err)
	}
	var question *api.SessionQuestion
	app.WaitUntil(15*time.Second, func() bool {
		main, err := client.GetSession(t.Context(), "default", main.Id)
		if err != nil || main.Busy || main.Question == nil || main.Question.Status != "open" {
			return false
		}
		question = main.Question
		return true
	})
	if err := client.SendMessage(t.Context(), "default", main.Id, api.MessageInput{
		Id: uuid.NewV7().String(), Text: "Delete Native Workshop", AnswersQuestionId: &question.Id,
	}); err != nil {
		t.Fatal(err)
	}
	// Re-expand the sidebar before verifying Native Workshop removal in the sidebar.
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	app.WaitFor("id:route-header >> text:Dex", 15*time.Second)
	app.WaitForGone("id:desktop-sidebar >> text:Native Workshop", 15*time.Second)
}

func TestUserOpensANeedsAttentionSessionFromActivity(t *testing.T) {
	t.Parallel()
	// Given a Session of the default Bot that waits for an answer.
	client := startNativeTestHTTP(t)
	setNativeTestModel(t, client, "tool")
	var session api.Session
	if err := client.doJSON(t.Context(), http.MethodPost, botPath("default")+"/sessions", nil, &session); err != nil {
		t.Fatal(err)
	}
	if err := client.SendMessage(t.Context(), "default", session.Id, api.MessageInput{
		Id: uuid.NewV7().String(), Text: `ask_user {"question":"Which one?","options":["Yes","No"]}`,
	}); err != nil {
		t.Fatal(err)
	}

	// When the desktop workspace opens.
	app := desktopTestWorkspace(t, client)
	id := strconv.FormatInt(session.Id, 10)
	// Then the header status pill is always visible even while the desktop sidebar is expanded.
	app.WaitFor(`label:"Sessions: 1 needs you"`, 15*time.Second)
	if app.Exists("id:sidebar-sessions") {
		t.Fatal("desktop sidebar should not render sidebar-sessions")
	}
	if app.Exists("id:desktop-sidebar >> id:sidebar-session-" + id) {
		t.Fatal("desktop sidebar contains a Session under Bots")
	}
	app.SetEnvironment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, ReduceMotion: true})
	app.Resize(800, 760)
	app.WaitFor("id:pad-rail", 10*time.Second)
	app.WaitFor(`label:"Sessions: 1 needs you"`, 15*time.Second)
	app.Press("id:open-activity")
	app.WaitFor("id:overlay-sessions-row-default-"+id, 10*time.Second)
	app.Press("id:overlay-sessions-row-default-" + id)
	app.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(app)
	embeddedRoute(app, "/b/default/s/"+id)
}

func TestUserKeepsActivityKeyboardFocusAcrossClockTicks(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless clock")
	}
	// Given a completed Session and an open Activity popover.
	client := startNativeTestHTTP(t)
	setNativeTestModel(t, client, "echo")
	var session api.Session
	if err := client.doJSON(t.Context(), http.MethodPost, botPath("default")+"/sessions", nil, &session); err != nil {
		t.Fatal(err)
	}
	if err := client.SendMessage(t.Context(), "default", session.Id, api.MessageInput{
		Id: uuid.NewV7().String(), Text: "Clock tick notes",
	}); err != nil {
		t.Fatal(err)
	}
	app := desktopTestWorkspace(t, client)
	app.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(app)
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	app.WaitFor(`label:"Sessions: 1 unread"`, 15*time.Second)
	app.Press("id:open-activity")
	const row = `label:"Clock tick notes, Done · Dex"`
	app.WaitFor(row, 10*time.Second)
	if !app.Find(row).Focused {
		t.Fatal("Activity did not initially focus the first row")
	}

	// When the Owner moves focus to the footer and back, then the clock ticks.
	app.Key("up")
	if !app.Find("id:all-sessions").Focused {
		t.Fatal("Up did not move focus to All sessions")
	}
	app.Key("down")
	if !app.Find(row).Focused {
		t.Fatal("Down did not move focus back to the row")
	}
	app.FastForward(15 * time.Second)
	app.Key("Return")

	// Then Enter opens the same Session without moving focus again.
	want := strconv.Quote("/b/default/s/" + strconv.FormatInt(session.Id, 10))
	if !webCommand(app, "dex-native-navigate", want) {
		t.Fatalf("Enter after the Activity clock tick did not open %s", want)
	}
}

func TestUserReadsWorkInActivityAndFindsItInAllSessions(t *testing.T) {
	t.Parallel()
	// Given a Desktop workspace where a spawned Session is actively running.
	client := startNativeTestHTTP(t)
	setNativeTestModel(t, client, "tool")
	var session api.Session
	if err := client.doJSON(t.Context(), http.MethodPost, botPath("default")+"/sessions", nil, &session); err != nil {
		t.Fatal(err)
	}
	gate := t.TempDir()
	if err := client.SendMessage(t.Context(), "default", session.Id, api.MessageInput{
		Id:   uuid.NewV7().String(),
		Text: `bash {"command":"deadline=$((SECONDS+30)); while test -d '` + gate + `'; do if (( SECONDS >= deadline )); then exit 1; fi; sleep 0.05; done"}`,
	}); err != nil {
		t.Fatal(err)
	}

	// When the Owner collapses the sidebar and opens the status pill, running work is visible there.
	app := desktopTestWorkspace(t, client)
	id := strconv.FormatInt(session.Id, 10)
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	app.WaitFor(`label:"Sessions: 1 running"`, 15*time.Second)
	app.Press("id:open-activity")
	app.WaitFor("id:overlay-sessions-running", 15*time.Second)
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	app.WaitFor("id:overlay-sessions-mark-read", 15*time.Second)
	app.Press("id:overlay-sessions-mark-read")
	// Then the result leaves unread Recent without leaving history.
	app.WaitFor("text:No recent sessions yet.", 15*time.Second)
	app.Press("id:all-sessions")
	row := "id:sessions-view >> label:Session #" + id + ", Idle"
	app.WaitUntil(15*time.Second, func() bool {
		updated, err := client.GetSession(t.Context(), "default", session.Id)
		if err == nil && updated.Title != "" {
			row = "id:sessions-view >> label:" + updated.Title + ", Idle"
		}
		return app.Exists(row)
	})
	app.Press(row)
	app.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(app)
	embeddedRoute(app, "/b/default/s/"+id)
}

func TestUserSeesTheRunningSessionIconRotateUnlessMotionIsReduced(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("requires the headless animator")
	}
	for name, os := range map[string]core.OS{"macOS": core.OSMacOS, "iOS": core.OSIOS, "Android": core.OSAndroid} {
		t.Run(name, func(t *testing.T) {
			for _, reduceMotion := range []bool{false, true} {
				app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
					return core.View{TestID: "running-status", Children: []core.Node{sessionStatusIcon(cx, api.SessionActivityStateRunning, 14)}}
				}, nsgotest.Environment(core.Environment{OS: os, ReduceMotion: reduceMotion}))
				icon := app.Find("id:running-status").Children[0]
				selector := fmt.Sprintf("view:%d", icon.ID)
				before := app.Animated(selector).Transform.Rotate
				app.Advance(1250 * time.Millisecond)
				after := app.Animated(selector).Transform.Rotate
				if (before == after) != reduceMotion {
					t.Errorf("rotation before=%v, after=%v with ReduceMotion=%v", before, after, reduceMotion)
				}
			}
		})
	}
}

func TestUserForksFromACompletedAssistantEntry(t *testing.T) {
	t.Parallel()
	items := []engine.Item{
		{Kind: "assistant", EntryID: 10},
		{Kind: "assistant", EntryID: 11}, {Kind: "tool", EntryID: 11},
		{Kind: "user", EntryID: 12},
	}
	if got := finishedAssistantEntry(items); got != 10 {
		t.Fatalf("fork entry = %d, want completed assistant entry 10", got)
	}
	if got := finishedAssistantEntry(items[1:]); got != 0 {
		t.Fatalf("forked without a valid answer at entry %d", got)
	}
}

func TestUserOpensAllSessionsFromTheOldBotLink(t *testing.T) {
	t.Parallel()
	// Given the global URL or a previously saved Bot link.
	for input, filter := range map[string]string{"/sessions": "", "/sessions?bot=ops": "ops", "/b/ops/sessions": "ops"} {
		// When native takes ownership of the route.
		route, ok := parseNativeRoute(input)
		// Then it opens the global list with the intended filter.
		if !ok || route.kind != routeSessions || route.botID != filter {
			t.Fatalf("%q: route=%+v valid=%v, want sessions with filter %q", input, route, ok, filter)
		}
		if roundTrip, ok := parseNativeRoute(route.path()); !ok || roundTrip != route {
			t.Fatalf("route round trip for %q: %+v", input, roundTrip)
		}
	}
}

func TestUserRefreshesBotsWhileOffline(t *testing.T) {
	t.Parallel()
	handler := startNativeDex(t, "").Handler()
	refresh := make(chan struct{}, 1)
	fail := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/bots" {
			select {
			case <-refresh:
				select {
				case <-fail:
					http.Error(w, "offline", http.StatusServiceUnavailable)
				case <-r.Context().Done():
				}
				return
			default:
			}
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		shell := workspaceShell{client: &workspaceClient{origin: server.URL}}
		shell.store = startWorkspaceStore(cx, shell.client, &workspaceHost{}, &nativeNotifications{}, func() { t.Error("unexpected sign-in") })
		return shell.bots(cx)
	}, nsgotest.Size(393, 852), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone}))
	app.WaitFor("id:bot-default", 15*time.Second)
	refresh <- struct{}{}
	app.PullToRefresh("id:bots-view")
	app.WaitUntil(5*time.Second, func() bool { return len(refresh) == 0 })
	if !app.Find("id:bots-view").Scroll.Refreshing {
		t.Fatal("spinner stopped before the refresh response")
	}
	close(fail)
	app.WaitUntil(10*time.Second, func() bool { return !app.Find("id:bots-view").Scroll.Refreshing })
	app.Find("id:bot-default")
}

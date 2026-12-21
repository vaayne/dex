package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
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
	readyNavigation(t, app)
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
	app.WaitFor("id:sidebar-bots >> text:Dex", 15*time.Second)
	app.AccessibilityAction("id:create-bot", core.ActionActivate)
	app.WaitFor("id:bot-name", 10*time.Second)
	app.Type("id:bot-name", "Native Workshop")
	app.Type("id:bot-instructions", "Write concise notes.")
	app.Press("id:submit-bot")
	app.WaitForGone("id:bot-name", 15*time.Second)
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
	model := sampleNavigation(t)
	model.Bots = append(model.Bots, navigationBot{ID: created.ID, Name: created.Name})
	sendNavigation(t, app, model)
	app.WaitFor("id:desktop-sidebar >> text:Native Workshop", time.Second)
	if !webCommand(app, "dex-native-action", `{"action":"openSession","botId":"`+created.ID+`"}`) {
		t.Fatal("missing open action")
	}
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

func TestAllSessionsFiltersDelegatedWorkAndForksOnTheOwner(t *testing.T) {
	t.Parallel()
	client := startNativeTestHTTP(t)
	setNativeTestModel(t, client, "echo")
	app := desktopTestWorkspace(t, client)
	var child api.Session
	if err := client.doJSON(t.Context(), http.MethodPost, "/api/bots/default/sessions", nil, &child); err != nil {
		t.Fatal(err)
	}
	if err := client.SendMessage(t.Context(), "default", child.Id, api.MessageInput{Id: uuid.NewV7().String(), Text: "Delegated work"}); err != nil {
		t.Fatal(err)
	}
	app.WaitUntil(10*time.Second, func() bool {
		c, err := client.GetSession(t.Context(), "default", child.Id)
		return err == nil && !c.Busy && c.Title != ""
	})
	main, err := client.GetMainSession(t.Context(), "default")
	if err != nil {
		t.Fatal(err)
	}
	model := sampleNavigation(t)
	model.Bots = append(model.Bots, navigationBot{ID: "parent", Name: "Parent"})
	model.SessionGroups = []navigationGroup{{ID: "unreadDone", Label: "Unread results", Sessions: []navigationSession{
		{ID: child.Id, BotID: "default", SourceBotIDs: []string{"parent", "default"}, Kind: "Session", Title: "Delegated work", State: "done", Unread: true, Actions: []string{"fork", "compact", "markRead"}},
	}}, {ID: "other", Label: "Other sessions", Sessions: []navigationSession{
		{ID: main.Id, BotID: "default", Kind: "Main", Title: "Main", State: "idle", Actions: []string{"fork", "compact", "clear"}},
	}}}
	sendNavigation(t, app, model)
	app.Press("id:bot-header-menu")
	app.WaitFor("id:session-switcher", time.Second)
	app.Press("id:sheet-all-sessions")
	expectNativeRoute(t, app, `{"action":"openAllSessions","botId":"default"}`, "/sessions?bot=default")
	app.Find("id:sessions-view >> text:Main chat")
	app.Press(fmt.Sprintf("id:session-actions-%d", main.Id))
	app.Press("text:Clear Main")
	app.Answer(0)
	if webCommand(app, "dex-native-action", `{"action":"refreshNavigation"}`) {
		t.Fatal("cancel cleared Main")
	}
	app.AccessibilityAction("id:sessions-bot-filter", core.ActionActivate)
	app.Press("role:menuitem Parent")
	expectNativeRoute(t, app, `{"action":"openAllSessions","botId":"parent"}`, "/sessions?bot=parent")
	app.Find("id:sessions-view >> text:Delegated work")
	if app.Exists("id:sessions-view >> text:Main chat") {
		t.Fatal("unrelated Main matched delegator")
	}
	for _, kind := range []string{"Automation", "Session"} {
		app.AccessibilityAction("id:sessions-kind-filter", core.ActionActivate)
		app.Press("role:menuitem " + kind)
		if app.Exists("id:sessions-view >> text:Delegated work") != (kind == "Session") {
			t.Fatal("wrong kind filter", kind)
		}
	}
	actions := fmt.Sprintf("id:session-actions-%d", child.Id)
	app.Press(actions)
	app.Find("text:Compact session")
	app.Press("text:Mark as read")
	app.WaitUntil(5*time.Second, func() bool { return webCommand(app, "dex-native-action", `{"action":"refreshNavigation"}`) })
	app.Press(actions)
	app.Press("text:Fork session")
	app.WaitUntil(10*time.Second, func() bool {
		var list api.SessionList
		if client.doJSON(t.Context(), http.MethodGet, "/api/bots/default/sessions", nil, &list) != nil {
			return false
		}
		for _, c := range list.Sessions {
			if c.Title == "Delegated work (fork)" {
				return webCommand(app, "dex-native-action", fmt.Sprintf(`{"action":"openSession","botId":"default","sessionId":%d}`, c.Id))
			}
		}
		return false
	})
}

func TestSidebarMarksAllUnreadResultsSeen(t *testing.T) {
	t.Parallel()
	client := startNativeTestHTTP(t)
	setNativeTestModel(t, client, "echo")
	app := desktopTestWorkspace(t, client)
	group := navigationGroup{ID: "unreadDone", Label: "Unread results"}
	for _, title := range []string{"First result", "Second result"} {
		var c api.Session
		if err := client.doJSON(t.Context(), http.MethodPost, "/api/bots/default/sessions", nil, &c); err != nil {
			t.Fatal(err)
		}
		if err := client.SendMessage(t.Context(), "default", c.Id, api.MessageInput{Id: uuid.NewV7().String(), Text: title}); err != nil {
			t.Fatal(err)
		}
		group.Sessions = append(group.Sessions, navigationSession{ID: c.Id, BotID: "default", Kind: "Session", Title: title, State: "done", Unread: true, Actions: []string{"markRead"}})
	}
	count := func() int {
		board, err := client.GetBoardAttention(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, row := range board.Sessions {
			if row.State == "done" {
				n++
			}
		}
		return n
	}
	app.WaitUntil(10*time.Second, func() bool { return count() == 2 })
	model := sampleNavigation(t)
	model.SessionGroups = []navigationGroup{group}
	sendNavigation(t, app, model)
	app.Press("id:bot-header-menu")
	app.WaitFor("id:session-switcher", time.Second)
	app.Press("id:sheet-mark-all-read")
	app.WaitUntil(10*time.Second, func() bool {
		return count() == 0 && webCommand(app, "dex-native-action", `{"action":"refreshNavigation"}`)
	})
}

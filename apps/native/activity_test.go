package main

import (
	"encoding/json/v2"
	"os"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/recally-io/dex/internal/api"
)

func sampleNavigation(t *testing.T) *navigationModel {
	t.Helper()
	data, err := os.ReadFile("../../docs/fixtures/host-bridge.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Messages []hostMessage `json:"webToHost"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, message := range fixture.Messages {
		if message.Op == "navigationModel" {
			return message.Model
		}
	}
	t.Fatal("missing model")
	return nil
}

func sendNavigation(t *testing.T, app *nsgotest.App, model *navigationModel) {
	t.Helper()
	raw, err := json.Marshal(hostMessage{Op: "navigationModel", Model: model})
	if err != nil {
		t.Fatal(err)
	}
	app.Emit(workspaceView, "hostMessage", string(raw))
}

func readyNavigation(t *testing.T, app *nsgotest.App) {
	t.Helper()
	app.WaitUntil(15*time.Second, func() bool { return len(app.QueryMounted(workspaceView)) == 1 })
	embeddedReady(app)
	if app.Exists("id:bots-view") {
		embeddedRoute(app, "/board")
	} else {
		embeddedRoute(app, "/b/default")
	}
	sendNavigation(t, app, sampleNavigation(t))
}

func TestSidebarUsesLatestNavigationModel(t *testing.T) {
	t.Parallel()
	app := desktopTestWorkspace(t, startNativeTestHTTP(t))
	embeddedRoute(app, "/b/default")
	app.WaitFor("id:desktop-sidebar >> text:Dex", time.Second)
	model := sampleNavigation(t)
	model.Bots = []navigationBot{{ID: "default", Name: "Renamed"}}
	sendNavigation(t, app, model)
	app.WaitFor("id:desktop-sidebar >> text:Renamed", time.Second)

	// The switcher reads the same live model: the session row updates and disappears with it.
	app.Press("id:bot-header-menu")
	app.WaitFor("id:session-switcher >> text:Review", time.Second)
	app.AccessibilityAction("id:session-default-2", core.ActionActivate)
	if !webCommand(app, "dex-native-action", `{"action":"openSession","botId":"default","sessionId":2}`) {
		t.Fatal("missing session action")
	}
	app.Press("id:bot-header-menu")
	model.SessionGroups = []navigationGroup{}
	sendNavigation(t, app, model)
	app.WaitForGone("id:session-switcher >> text:Review", time.Second)
}

func TestUserOpensSessionsFromTheDesktopMenu(t *testing.T) {
	t.Parallel()
	app := desktopTestWorkspace(t, startNativeTestHTTP(t))
	app.Resize(1280, 800)
	app.ChooseMenu("View", "All sessions")
	expectNativeRoute(t, app, `{"action":"sessions"}`, "/sessions")
	app.WaitFor("id:sessions-view", 5*time.Second)
	if app.Exists("id:right-panel") {
		t.Fatal("desktop opened a right panel")
	}
}

func TestActivityCountsOnlyOwnerActions(t *testing.T) {
	t.Parallel()
	board := &api.BoardAttention{Results: []api.AutomationResultSummary{{BotId: "ops"}}}
	if n, _ := attentionForBot(board, ""); n != 0 {
		t.Fatalf("Updates counted as Needs you: %d", n)
	}
	board.TaskAttention = &[]api.BoardAttentionTaskReview{{Key: "T-1", Title: "Review", AssigneeBotId: "ops"}}
	board.Automations = []api.BoardAttentionAutomation{{BotId: "editor", Name: "Digest", Setup: true}}
	if count, _ := attentionForBot(board, ""); count != 2 {
		t.Fatalf("owner actions: %d", count)
	}
	board.Sessions = []api.BoardAttentionSession{{BotId: "ops", Id: 42, Question: &api.BoardAttentionQuestion{Id: "ask"}}}
	board.Automations[0].TargetSessionId = new(int64(11))
	held := &api.ListHeldEvents200JSONResponse{Total: 3, Events: []api.HeldEvent{{Id: "e1", EventType: "Review"}}}
	if n, _ := attentionForBot(board, "ops"); n != 2 || workspaceStatusOf(board, held).Attention != 6 {
		t.Fatalf("owner actions: %d", n)
	}
}

func expectNativeRoute(t *testing.T, app *nsgotest.App, detail, path string) {
	t.Helper()
	if !webCommand(app, "dex-native-action", detail) {
		t.Fatalf("missing action %s", detail)
	}
	app.Emit(workspaceView, "hostMessage", `{"op":"openNativeRoute","route":"`+path+`"}`)
}

func TestNativeListRequiresConfirmedPaneBeforeOpeningChat(t *testing.T) {
	t.Parallel()
	app := nsgotest.Start(t, root, nsgotest.Size(393, 852), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, ReduceMotion: true}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	app.WaitFor("id:navigation-loading", 15*time.Second)
	open := func(route string) {
		app.Emit(workspaceView, "hostMessage", `{"op":"openNativeRoute","route":"`+route+`"}`)
	}
	open("/b/default")
	app.Find("id:bots-view")
	embeddedReady(app)
	open("/b/default")
	app.Find("id:bots-view")
	app.Advance(3 * time.Second)
	app.Find("id:reload-navigation")
	before := app.FindMounted(workspaceView).ID
	app.Press("id:reload-navigation")
	if app.FindMounted(workspaceView).ID == before {
		t.Fatal("Reload kept the old pane")
	}
	readyNavigation(t, app)
	for _, path := range []string{"//host", "/board", "/b/default/s/bad", "/b/default/bot"} {
		open(path)
		app.Find("id:bots-view")
	}
	app.Press("id:mobile-search")
	app.Type("id:command-search", "Review")
	app.Submit("id:command-search")
	expectNativeRoute(t, app, `{"action":"openSession","botId":"default","sessionId":2}`, "/b/default/s/2")
	embeddedRoute(app, "/b/default/s/2")
	if webCommandCount(app, "dex-native-navigate", `"/b/default/s/2"`) != 1 {
		t.Fatal("expected one Chat transition")
	}
	open("/b/default")
	if webCommand(app, "dex-native-navigate", `"/b/default"`) {
		t.Fatal("active Web pane accepted a Chat handoff")
	}
	app.Back()
	app.Find("id:bots-view")
	app.Emit(workspaceView, "hostReset", nil)
	app.Find("id:navigation-loading")
	app.Advance(3 * time.Second)
	app.Find("id:reload-navigation")
	before = app.FindMounted(workspaceView).ID
	app.Press("id:reload-navigation")
	if app.FindMounted(workspaceView).ID == before {
		t.Fatal("Reload after reset kept the old pane")
	}
	readyNavigation(t, app)
	app.Find("id:bot-default")
}

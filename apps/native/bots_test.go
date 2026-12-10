package main

import (
	"net/http"
	"net/http/httptest"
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
	setNativeTestModel(t, client, "echo")
	app := desktopTestWorkspace(t, client)
	app.WaitFor("id:desktop-sidebar >> text:Dex", 15*time.Second)
	app.AccessibilityAction("id:create-bot", core.ActionActivate)
	app.WaitFor("id:bot-name", 10*time.Second)
	app.Type("id:bot-name", "Native Workshop")
	app.Type("id:bot-instructions", "Write concise notes.")
	app.Press("id:submit-bot")
	app.WaitFor("id:open-sessions", 15*time.Second)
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
	if created.ID == "" || created.Instructions != "Write concise notes." {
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
	app.Press("id:open-sessions")
	app.WaitFor("id:sessions-popover >> text:"+extra.Title, 15*time.Second)
	app.Press("id:all-sessions")
	app.WaitFor("id:sessions-view", 15*time.Second)
	app.WaitFor("id:sessions-view >> text:Main Chat", 15*time.Second)
	app.WaitFor("id:sessions-view >> text:"+extra.Title, 15*time.Second)
	actions := "id:session-actions-" + strconv.FormatInt(extra.Id, 10)
	app.Press(actions)
	app.Press("text:Archive session")
	app.WaitFor("id:sessions-view >> text:Archived", 15*time.Second)
	app.Press(actions)
	app.Press("text:Unarchive session")
	app.WaitForGone("id:sessions-view >> text:Archived", 15*time.Second)
	app.Press("id:sessions-view >> text:" + extra.Title)
	app.WaitForGone("id:sessions-view", 10*time.Second)
	app.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(app)
	extraPath := "/b/" + created.ID + "/s/" + strconv.FormatInt(extra.Id, 10)
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-navigate", strconv.Quote(extraPath)) })
	embeddedRoute(app, extraPath)
	app.Press("id:open-sessions")
	app.WaitFor("id:sessions-popover >> text:Main Chat", 10*time.Second)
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
}

func TestUserOpensANeedsAttentionSessionFromTheSidebar(t *testing.T) {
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
	row := "id:desktop-sidebar >> id:sidebar-session-" + id

	// Then the Session is listed under the Bot in Desktop with its state, and also in the Pad/Mobile left drawer.
	app.WaitFor(row+" >> text:Needs you", 15*time.Second)
	app.SetEnvironment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, ReduceMotion: true})
	app.Resize(800, 760)
	app.WaitFor("id:pad-rail", 10*time.Second)
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	drawerRow := "id:drawer-sidebar >> id:sidebar-session-" + id
	app.WaitFor(drawerRow, 10*time.Second)
	app.Press(drawerRow)
	app.WaitForGone("id:sidebar-drawer", 10*time.Second)
	app.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(app)
	embeddedRoute(app, "/b/default/s/"+id)
}

func TestUserSeesHeaderRunningPillWhileDesktopSidebarIsOpen(t *testing.T) {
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

	// When the wide Desktop sidebar is open, both the sidebar Session row and the Chat header running pill appear.
	app := desktopTestWorkspace(t, client)
	id := strconv.FormatInt(session.Id, 10)
	app.WaitFor("id:desktop-sidebar >> id:sidebar-session-"+id+" >> text:Running", 15*time.Second)
	app.WaitFor("id:open-sessions >> text:1 running", 15*time.Second)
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

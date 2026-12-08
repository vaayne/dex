package main

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
	"uuid"

	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/recally-io/dex/internal/api"
)

func startNativeTestHTTP(t *testing.T, token string) *workspaceClient {
	t.Helper()
	dex := startNativeDex(t, token)
	remote := httptest.NewServer(dex.Handler())
	t.Cleanup(func() { remote.CloseClientConnections(); remote.Close() })
	return &workspaceClient{origin: remote.URL, token: token}
}

func desktopTestWorkspace(t *testing.T, client *workspaceClient) *nsgotest.App {
	t.Helper()
	app := startMacDesktop(t, root, nsgotest.Storage(map[string]string{savedOriginKey: client.origin}), nsgotest.Secrets(map[string]string{tokenAccount(client.origin): client.token}), nsgotest.Size(1120, 760))
	app.WaitFor("id:desktop-shell", 15*time.Second)
	return app
}

func TestUserCreatesABotAndOpensItsSessions(t *testing.T) {
	t.Parallel()
	client := startNativeTestHTTP(t, "")
	setNativeTestModel(t, client, "echo")
	app := desktopTestWorkspace(t, client)
	app.WaitFor("id:desktop-sidebar >> text:Dex", 15*time.Second)
	app.Press("id:create-bot")
	app.WaitFor("id:bot-name", 10*time.Second)
	app.Type("id:bot-name", "Native Workshop")
	app.Type("id:bot-instructions", "Write concise notes.")
	app.Press("id:submit-bot")
	app.WaitFor("id:open-sessions", 15*time.Second)
	app.WaitFor("id:chat-view >> text:Native Workshop", 15*time.Second)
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
	app.WaitFor("id:sessions-view", 15*time.Second)
	app.Find("id:sessions-view >> text:Main Chat")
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
	app.WaitFor("id:open-sessions >> text:"+extra.Title, 15*time.Second)
}

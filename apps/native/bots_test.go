package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/recally-io/dex/internal/api"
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

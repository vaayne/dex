package main

import (
	"net/http"
	"slices"
	"testing"
	"time"
	"uuid"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/recally-io/dex/internal/api"
)

func TestUserOpensEmbeddedPagesOnlyWhileVisible(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless mobile shell")
	}
	app := nsgotest.Start(t, root, nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone}),
		nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	app.WaitFor("id:mobile-shell", 15*time.Second)
	if len(app.QueryMounted("id:dex-workspace")) != 0 {
		t.Fatal("Bots mounted a WebView")
	}
	app.SelectTab("id:tab-bar", 2)
	app.Find("id:dex-workspace")
	app.SelectTab("id:tab-bar", 0)
	if len(app.QueryMounted("id:dex-workspace")) != 0 {
		t.Fatal("the hidden Integrations tab kept a mounted WebView")
	}
	app.SelectTab("id:tab-bar", 3)
	app.Find("id:settings-index")
	app.Press("role:button Providers")
	web := app.Find("id:dex-workspace")
	app.Emit("id:dex-workspace", "hostMessage", `{"op":"ready","embedded":true}`)
	app.Emit("id:dex-workspace", "hostMessage", `{"op":"openNativeRoute","route":"/b/default/s/42"}`)
	app.Find("id:chat-view")
	if len(app.QueryMounted("id:dex-workspace")) != 0 {
		t.Fatalf("WebView %v stayed mounted after native handoff", web.ID)
	}
}

func TestUserSeesTheActiveSessionInTheMobileChatHeader(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless mobile shell")
	}
	dex := startNativeDex(t, "")
	client := &workspaceClient{origin: localWorkspaceTarget, local: dex.Handler()}
	setNativeTestModel(t, client, "echo")
	var child api.Session
	if err := client.doJSON(t.Context(), http.MethodPost, "/api/bots/default/sessions", nil, &child); err != nil {
		t.Fatal(err)
	}
	if err := client.SendMessage(t.Context(), "default", child.Id, api.MessageInput{Id: uuid.NewV7().String(), Text: "Workshop notes"}); err != nil {
		t.Fatal(err)
	}
	for _, platform := range []struct {
		name string
		os   core.OS
	}{{"iOS", core.OSIOS}, {"Android", core.OSAndroid}} {
		t.Run(platform.name, func(t *testing.T) {
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				host := &workspaceHost{target: localWorkspaceTarget}
				notices := new(nativeNotifications)
				authExpired := func() { t.Error("local workspace requested sign-in") }
				s := &workspaceShell{scope: cx, client: client, host: host, notices: notices, authExpired: authExpired,
					createBot: core.NewSignal(cx, false), search: core.NewSignal(cx, false), chatDrafts: make(map[nativeRoute]*chatDraft),
					sharedTick: core.NewSignal(cx, 0), artifactsBot: core.NewSignal(cx, ""), chatSessionName: core.NewSignal(cx, "")}
				s.store = startWorkspaceStore(cx, client, host, notices, authExpired)
				return s.mobile(cx, func(func() bool) {})
			}, nsgotest.Environment(core.Environment{OS: platform.os, Idiom: core.IdiomPhone}))
			app.WaitFor("id:bots-view >> role:button Dex", 15*time.Second)
			app.AccessibilityAction("id:bots-view >> role:button Dex", core.ActionActivate)
			app.WaitFor("id:route-header >> text:Dex · Main Chat", 15*time.Second)
			app.AccessibilityAction("id:open-sessions", core.ActionActivate)
			const childRow = "id:sessions-view >> role:button Workshop notes"
			app.WaitFor(childRow, 15*time.Second)
			app.AccessibilityAction(childRow, core.ActionActivate)
			app.WaitFor("id:route-header >> text:Dex · Workshop notes", 15*time.Second)
		})
	}
}

func TestUserSearchesAndMovesBetweenEmbeddedSettingsPages(t *testing.T) {
	t.Parallel()
	app := startMacDesktop(t, root, nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}), nsgotest.Size(1120, 760))
	app.WaitFor("id:desktop-shell", 15*time.Second)
	selectPage := func(title string) {
		t.Helper()
		app.Key("mod+k")
		app.WaitFor("id:command-search", 10*time.Second)
		app.Type("id:command-search", title)
		app.WaitFor("id:command-search >> role:option "+title, 10*time.Second)
		// Select the matched result without hit-testing the list as it reflows.
		app.Submit("id:command-search")
		app.WaitForGone("id:command-search", 10*time.Second)
	}
	selectPage("General")
	initial := app.WaitFor("id:dex-workspace", 10*time.Second).ID
	app.Emit("id:dex-workspace", "hostMessage", `{"op":"ready","embedded":true}`)
	received := func(path string) bool {
		return slices.ContainsFunc(app.Find("id:dex-workspace").NativeCommands, func(command nsgotest.NativeCommand) bool {
			return command.Args == `{"name":"dex-native-navigate","detail":"`+path+`"}`
		})
	}
	// A Web link can change the document URL without changing the native route.
	// Selecting that native route again must still send a navigation command.
	selectPage("General")
	app.WaitUntil(10*time.Second, func() bool { return received("/settings/general") })
	selectPage("Plugins")
	app.WaitUntil(10*time.Second, func() bool { return received("/settings/plugins") })
	if app.Find("id:dex-workspace").ID != initial {
		t.Fatal("moving between embedded pages replaced the WebView")
	}
	app.ChooseMenu("Dex", "Settings…")
	app.Find("id:settings-index")
	if app.Exists("id:dex-workspace") {
		t.Fatal("the native Settings index mounted a WebView")
	}
}

func TestUserChangesNativeAppearanceInSettings(t *testing.T) {
	t.Parallel()
	app := startMacDesktop(t, root, nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget, appearanceKey: "light"}))
	app.WaitFor("id:desktop-shell", 15*time.Second)
	if app.Appearance != core.AppearanceLight {
		t.Fatal("Dex did not restore the saved appearance")
	}
	app.ChooseMenu("Dex", "Settings…")
	app.Press("role:button Dark")
	if saved, _ := app.Storage().GetItem(appearanceKey); saved != "dark" || app.Appearance != core.AppearanceDark {
		t.Fatalf("appearance = %v; saved = %q", app.Appearance, saved)
	}
}

func TestUserRoutesOnlyToKnownWorkspacePages(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"/bots", "/b/default", "/b/default/s/9223372036854775807", "/board?bot=default", "/settings", "/integrations?section=mcp&target=default", "/board/results/run-123"} {
		r, ok := parseNativeRoute(raw)
		if !ok || r.path() != raw {
			t.Errorf("parse %q = %q, %t", raw, r.path(), ok)
		}
	}
	for _, raw := range []string{"//outside.test/settings", "https://outside.test/bots", "/b/default/s/-1", "/b/default/s/9223372036854775808", "/settings/%67eneral", "/board/results", "/b/../bot", "/settings/unknown"} {
		if _, ok := parseNativeRoute(raw); ok {
			t.Errorf("accepted %q", raw)
		}
	}
}

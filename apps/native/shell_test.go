package main

import (
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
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

func TestUserSearchesAndMovesBetweenEmbeddedSettingsPages(t *testing.T) {
	t.Parallel()
	app := startMacDesktop(t, root, nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	app.WaitFor("id:desktop-shell", 15*time.Second)
	app.Key("mod+k")
	app.Find("id:command-search")
	app.Press("text:Providers")
	initial := app.Find("id:dex-workspace").ID
	app.Emit("id:dex-workspace", "hostMessage", `{"op":"ready","embedded":true}`)
	app.Key("mod+k")
	app.Press("text:Plugins")
	view := app.Find("id:dex-workspace")
	if view.ID != initial {
		t.Fatal("moving between embedded pages replaced the WebView")
	}
	if !slices.ContainsFunc(view.NativeCommands, func(command nsgotest.NativeCommand) bool {
		return command.Args == `{"name":"dex-native-navigate","detail":"/settings/plugins"}`
	}) {
		t.Fatal("the embedded pane did not receive the new route")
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

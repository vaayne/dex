package main

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

const workspaceView = "id:dex-workspace"

func embeddedReady(app *nsgotest.App) {
	app.Emit(workspaceView, "hostMessage", `{"op":"ready","embedded":true}`)
}

func embeddedRoute(app *nsgotest.App, path string) {
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedRoute","route":`+strconv.Quote(path)+`}`)
}

func webCommand(app *nsgotest.App, event, detail string) bool {
	return slices.ContainsFunc(app.FindMounted(workspaceView).NativeCommands, func(command nsgotest.NativeCommand) bool {
		return command.Args == `{"name":`+strconv.Quote(event)+`,"detail":`+detail+`}`
	})
}

func TestUserKeepsTheMobileCanvasAcrossNativePagesAndSessions(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless mobile shell")
	}
	app := nsgotest.Start(t, root, nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	app.WaitFor("id:bots-view", 15*time.Second)
	app.SelectTab("id:tab-bar", 3)
	app.WaitFor("id:settings-index", 10*time.Second)
	app.WaitForGone("id:bots-view", 10*time.Second)
	app.SelectTab("id:tab-bar", 0)
	app.WaitFor("id:bots-view >> role:button Dex", 10*time.Second)
	app.AccessibilityAction("id:bots-view >> role:button Dex", core.ActionActivate)
	id := app.WaitFor(workspaceView, 10*time.Second).ID
	embeddedReady(app)
	embeddedRoute(app, "/b/default")
	app.WaitFor("id:route-header >> text:Dex", 10*time.Second)
	app.AccessibilityAction("id:open-sessions", core.ActionActivate)
	app.WaitFor("id:all-sessions", 10*time.Second)
	app.AccessibilityAction("id:all-sessions", core.ActionActivate)
	app.WaitFor("id:sessions-view", 10*time.Second)
	app.WaitForGone(workspaceView, 10*time.Second)
	if app.FindMounted(workspaceView).ID != id {
		t.Fatal("Sessions replaced the canvas")
	}
	// The hidden canvas cannot navigate the native page.
	embeddedRoute(app, "/b/default")
	app.Find("id:sessions-view")
	app.Back()
	app.WaitFor(workspaceView, 10*time.Second)
	if webCommand(app, "dex-native-navigate", `"/b/default"`) {
		t.Fatal("returning to Main navigated the canvas again")
	}
	embeddedRoute(app, "/b/default/s/42")
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":"/b/default/s/42","title":"Workshop notes"}`)
	app.WaitFor("id:route-header >> text:Workshop notes", 10*time.Second)
	app.AccessibilityAction("id:open-sessions", core.ActionActivate)
	app.WaitFor("id:all-sessions", 10*time.Second)
	app.AccessibilityAction("id:all-sessions", core.ActionActivate)
	app.WaitFor("id:sessions-view", 10*time.Second)
	app.Back()
	app.WaitFor("id:route-header >> text:Workshop notes", 10*time.Second)
	if app.Find(workspaceView).ID != id {
		t.Fatal("returning to the child session replaced the canvas")
	}

	app.AccessibilityAction("id:open-artifacts", core.ActionActivate)
	app.WaitFor("id:all-artifacts", 10*time.Second)
	app.AccessibilityAction("id:all-artifacts", core.ActionActivate)
	app.WaitFor("id:route-header >> text:Artifacts", 10*time.Second)
	if app.Find(workspaceView).ID != id {
		t.Fatal("opening Artifacts replaced the canvas")
	}
	app.Back()
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-navigate", `"/b/default/s/42"`) })
	embeddedRoute(app, "/b/default/s/42")
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":"/b/default/s/42","title":"Workshop notes"}`)
	app.WaitFor("id:route-header >> text:Workshop notes", 10*time.Second)

	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedOverlay","open":true}`)
	app.AccessibilityAction("role:button Back", core.ActionActivate)
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-back", "true") })
	app.Find("id:route-header >> text:Workshop notes")
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedOverlay","open":false}`)
	app.Back()
	app.WaitFor("id:route-header >> text:Dex", 10*time.Second)
	if app.Exists("id:route-header >> text:Workshop notes") {
		t.Fatal("Back did not return to Main Chat")
	}
}

func TestUserSharesToTheChosenBotAfterTheCanvasIsReady(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless mobile share driver")
	}
	app := nsgotest.Start(t, root, nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	app.WaitFor("id:bots-view >> role:button Dex", 15*time.Second)
	app.ReceiveShare(core.SharedItem{Text: "Shared notes"})
	app.WaitFor(workspaceView, 10*time.Second)
	const draft = `{"botId":"default","text":"Shared notes"}`
	if webCommand(app, "dex-native-share", draft) {
		t.Fatal("sent a share before the canvas was ready")
	}
	embeddedReady(app)
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-share", draft) })
}

func TestUserSearchesAndMovesBetweenEmbeddedSettingsPages(t *testing.T) {
	t.Parallel()
	app := startMacDesktop(t, root, nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}), nsgotest.Size(1120, 760))
	initial := app.WaitFor(workspaceView, 15*time.Second).ID
	selectPage := func(title string) {
		t.Helper()
		app.Key("mod+k")
		app.WaitFor("id:command-search", 10*time.Second)
		app.Type("id:command-search", title)
		app.WaitFor("id:command-search >> role:option "+title, 10*time.Second)
		app.Submit("id:command-search")
		app.WaitForGone("id:command-search", 10*time.Second)
	}
	selectPage("General")
	embeddedReady(app)
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-navigate", `"/settings/general"`) })
	// A late report from the cold-start Chat cannot replace the selected Settings page.
	embeddedRoute(app, "/b/default")
	app.Find("id:route-header >> text:Settings")
	embeddedRoute(app, "/settings/general")
	embeddedRoute(app, "/settings/runners")
	app.Find("id:route-header >> text:Settings")
	app.ChooseMenu("Dex", "Settings…")
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-navigate", `"/settings/general"`) })
	if app.FindMounted(workspaceView).ID != initial {
		t.Fatal("Settings unmounted the canvas")
	}
	embeddedRoute(app, "/settings/general")
	selectPage("General")
	if app.WaitFor(workspaceView, 10*time.Second).ID != initial {
		t.Fatal("returning to the confirmed page reloaded the canvas")
	}
}

func TestUserChangesNativeAppearanceInSettings(t *testing.T) {
	t.Parallel()
	app := startMacDesktop(t, root, nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget, appearanceKey: "light"}))
	app.WaitFor("id:desktop-shell", 15*time.Second)
	if app.Appearance != core.AppearanceLight {
		t.Fatal("Dex did not restore the saved appearance")
	}
	app.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(app)
	app.Press("id:sidebar-settings")
	app.WaitFor("id:route-header >> text:Settings", 10*time.Second)
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-navigate", `"/settings/general"`) })
	app.Emit(workspaceView, "hostMessage", `{"op":"appearance","value":"dark"}`)
	if saved, _ := app.Storage().GetItem(appearanceKey); saved != "dark" || app.Appearance != core.AppearanceDark {
		t.Fatalf("desktop appearance = %v; saved = %q", app.Appearance, saved)
	}
	app.Press("id:sidebar-search")
	app.WaitFor("id:command-search", 10*time.Second)
	app.Key("escape")
	app.WaitForGone("id:command-search", 10*time.Second)
	app.Press("id:sidebar-workspace")
	app.WaitFor("text:Switch Workspace", 10*time.Second)

	if nsgotest.Target() != "" {
		return
	}
	mobile := nsgotest.Start(t, root, nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone}),
		nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget, appearanceKey: "light"}))
	mobile.WaitFor("id:bots-view", 15*time.Second)
	mobile.SelectTab("id:tab-bar", 3)
	mobile.WaitFor("id:settings-index", 10*time.Second)
	mobile.Press("id:settings-appearance >> text:Dark")
	if saved, _ := mobile.Storage().GetItem(appearanceKey); saved != "dark" || mobile.Appearance != core.AppearanceDark {
		t.Fatalf("mobile appearance = %v; saved = %q", mobile.Appearance, saved)
	}
}

func TestUserTogglesAndSyncsDesktopChatWidth(t *testing.T) {
	t.Parallel()
	app := startMacDesktop(t, root, nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}), nsgotest.Size(1120, 760))
	app.WaitFor("id:desktop-shell", 15*time.Second)
	app.WaitFor(workspaceView, 15*time.Second)
	app.WaitFor("id:toggle-chat-width", 10*time.Second)
	embeddedReady(app)
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-chat-width", `"centered"`) })

	app.Press("id:toggle-chat-width")
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-chat-width", `"wide"`) })
	if saved, _ := app.Storage().GetItem(chatWidthKey); saved != chatWidthWide {
		t.Fatalf("saved chat width = %q, want %q", saved, chatWidthWide)
	}
	app.WaitFor("role:button Use centered reading width", 10*time.Second)

	app.Emit(workspaceView, "hostMessage", `{"op":"chatWidth","value":"centered"}`)
	app.WaitUntil(10*time.Second, func() bool {
		saved, _ := app.Storage().GetItem(chatWidthKey)
		return saved == chatWidthCentered
	})
	app.WaitFor("role:button Use wide reading width", 10*time.Second)

	restored := startMacDesktop(t, root, nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget, chatWidthKey: chatWidthWide}), nsgotest.Size(1120, 760))
	restored.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(restored)
	restored.WaitUntil(10*time.Second, func() bool { return webCommand(restored, "dex-native-chat-width", `"wide"`) })

	if nsgotest.Target() != "" {
		return
	}
	mobile := nsgotest.Start(t, root, nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone}),
		nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	mobile.WaitFor("id:bots-view >> role:button Dex", 15*time.Second)
	mobile.AccessibilityAction("id:bots-view >> role:button Dex", core.ActionActivate)
	mobile.WaitFor(workspaceView, 10*time.Second)
	if mobile.Exists("id:toggle-chat-width") {
		t.Fatal("mobile chat header rendered the desktop reading width toggle")
	}
}

func TestUserSeesMobileSearchSheetAboveKeyboard(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless mobile shell")
	}
	env := core.Environment{
		OS:             core.OSIOS,
		Idiom:          core.IdiomPhone,
		SafeArea:       core.Edges{Top: 59, Bottom: 34},
		KeyboardHeight: 336,
		ReduceMotion:   true,
	}
	app := nsgotest.Start(t, root, nsgotest.Size(393, 852), nsgotest.Environment(env), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	app.WaitFor("id:bots-view", 15*time.Second)
	app.AccessibilityAction("role:button Search", core.ActionActivate)
	cmd := app.WaitFor("id:command-search", 10*time.Second)
	frame := cmd.WindowFrame()
	if frame.Origin.Y < 59 {
		t.Fatalf("search top = %v, overlaps top safe area 59", frame.Origin.Y)
	}
	if bottom := frame.Origin.Y + frame.Size.Height; bottom > 852-336 {
		t.Fatalf("search bottom = %v, overlaps keyboard top %v", bottom, 852-336)
	}
	if frame.Size.Height < 300 {
		t.Fatalf("search height = %v, want at least 300pt above keyboard", frame.Size.Height)
	}
}

func TestUserRoutesOnlyToKnownWorkspacePages(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"/bots", "/b/default", "/b/default/s/9223372036854775807", "/board?bot=default", "/settings", "/settings/secrets?bot=default", "/integrations?section=mcp&target=default", "/integrations?section=plugins", "/board/results/run-123"} {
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

func TestMobileParentFollowsBotProfileDrilldown(t *testing.T) {
	t.Parallel()
	cases := []struct {
		route string
		want  string
	}{
		{"/b/default/bot", "/b/default"},
		{"/b/default/integrations", "/b/default/bot"},
		{"/b/default/secrets", "/b/default/bot"},
		{"/b/default/channels/telegram", "/b/default/bot"},
		{"/b/default/automations", "/b/default"},
		{"/b/default/automations/daily", "/b/default/automations"},
		{"/b/default/artifacts", "/b/default"},
		{"/settings/secrets", "/settings"},
	}
	for _, tc := range cases {
		r, ok := parseNativeRoute(tc.route)
		if !ok {
			t.Fatalf("parse %q failed", tc.route)
		}
		got := mobileParent(r, nativeRoute{}, nativeRoute{})
		if got == nil || got.path() != tc.want {
			t.Errorf("mobileParent(%q) = %v, want %q", tc.route, got, tc.want)
		}
	}
}

package main

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/recally-io/dex/internal/api"
)

const workspaceView = "id:dex-workspace"

func embeddedReady(app *nsgotest.App) {
	app.Emit(workspaceView, "hostMessage", `{"op":"ready","embedded":true}`)
}

func embeddedRoute(app *nsgotest.App, path string) {
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedRoute","route":`+strconv.Quote(path)+`}`)
}

func webCommandCount(app *nsgotest.App, event, detail string) int {
	want := `{"name":` + strconv.Quote(event) + `,"detail":` + detail + `}`
	count := 0
	for _, command := range app.FindMounted(workspaceView).NativeCommands {
		if command.Args == want {
			count++
		}
	}
	return count
}

func webCommand(app *nsgotest.App, event, detail string) bool {
	return webCommandCount(app, event, detail) > 0
}

func TestUserKeepsTheMobileCanvasAcrossNativePagesAndSessions(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless mobile shell")
	}
	app := nsgotest.Start(t, root, nsgotest.Size(393, 852), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, ReduceMotion: true}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	id := app.WaitFor(workspaceView, 15*time.Second).ID
	embeddedReady(app)
	embeddedRoute(app, "/b/default")
	app.WaitFor("id:route-header >> text:Dex", 10*time.Second)

	// Top-left opens the sidebar drawer directly over Chat rather than returning to a list page.
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	app.WaitFor("id:sidebar-drawer", 10*time.Second)
	app.Press("id:drawer-settings")
	app.WaitForGone("id:sidebar-drawer", 10*time.Second)
	app.WaitFor("id:route-header >> text:Settings", 10*time.Second)
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-navigate", `"/settings/general"`) })
	embeddedRoute(app, "/settings/general")

	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	app.WaitFor("id:sidebar-drawer", 10*time.Second)
	app.Press("id:drawer-sidebar >> text:Dex")
	app.WaitForGone("id:sidebar-drawer", 10*time.Second)
	app.WaitFor("id:route-header >> text:Dex", 10*time.Second)
	embeddedRoute(app, "/b/default")
	if app.Find(workspaceView).ID != id {
		t.Fatal("navigating via the drawer replaced the canvas")
	}

	app.AccessibilityAction("id:open-activity", core.ActionActivate)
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
	beforeReturn := webCommandCount(app, "dex-native-navigate", `"/b/default"`)
	app.Back()
	app.WaitFor(workspaceView, 10*time.Second)
	if webCommandCount(app, "dex-native-navigate", `"/b/default"`) != beforeReturn {
		t.Fatal("returning to Main navigated the canvas again")
	}
	embeddedRoute(app, "/b/default/s/42")
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":"/b/default/s/42","title":"Workshop notes","main":false}`)
	app.WaitFor("id:route-header >> text:Workshop notes", 10*time.Second)
	app.AccessibilityAction("id:open-activity", core.ActionActivate)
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
	app.WaitUntil(10*time.Second, func() bool {
		return webCommand(app, "dex-native-navigate", `"/artifacts?session=42"`)
	})
	embeddedRoute(app, "/b/default/artifacts?session=42")
	app.WaitFor("id:route-header >> text:Artifacts", 10*time.Second)
	if app.Find(workspaceView).ID != id {
		t.Fatal("opening Artifacts replaced the canvas")
	}
	app.Back()
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-navigate", `"/b/default/s/42"`) })
	embeddedRoute(app, "/b/default/s/42")
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":"/b/default/s/42","title":"Workshop notes","main":false}`)
	app.WaitFor("id:route-header >> text:Workshop notes", 10*time.Second)

	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedOverlay","open":true}`)
	app.Back()
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-back", "true") })
	app.Find("id:route-header >> text:Workshop notes")
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedOverlay","open":false}`)
	app.Back()
	app.WaitFor("id:route-header >> text:Dex", 10*time.Second)
	if app.Exists("id:route-header >> text:Workshop notes") {
		t.Fatal("Back did not return to Main Chat")
	}
}

func TestUserKeepsMainOnTheBotRowWhenOpeningItByID(t *testing.T) {
	t.Parallel()
	client := startNativeTestHTTP(t)
	main, err := client.GetMainSession(t.Context(), "default")
	if err != nil {
		t.Fatal(err)
	}
	var session api.Session
	if err := client.doJSON(t.Context(), http.MethodPost, botPath("default")+"/sessions", nil, &session); err != nil {
		t.Fatal(err)
	}

	app := desktopTestWorkspace(t, client)
	app.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(app)
	embeddedRoute(app, "/b/default")
	const sidebar = "id:desktop-sidebar >> "
	const botRow = sidebar + "label:Dex"
	app.WaitFor(botRow, 10*time.Second)

	// An Artifact source can open Main by ID. It must not appear twice in navigation.
	mainID := strconv.FormatInt(main.Id, 10)
	mainPath := "/b/default/s/" + mainID
	embeddedRoute(app, mainPath)
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":`+strconv.Quote(mainPath)+`,"title":"Main Chat","main":true}`)
	app.WaitFor("id:route-header >> text:Main Chat", 10*time.Second)
	if app.Exists(sidebar+"id:sidebar-session-"+mainID) || !app.Find(botRow).Props.Selected {
		t.Fatal("Main opened by ID should select only the Bot row")
	}

	// A Session still selects its Bot after the pane identifies it as non-Main.
	id := strconv.FormatInt(session.Id, 10)
	path := "/b/default/s/" + id
	embeddedRoute(app, path)
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":`+strconv.Quote(path)+`,"title":"Old session","main":false}`)
	app.WaitFor("id:route-header >> text:Old session", 10*time.Second)
	if app.Exists(sidebar+"id:sidebar-session-"+id) || !app.Find(botRow).Props.Selected {
		t.Fatal("Session should select only its Bot")
	}
	embeddedRoute(app, "/board")
	app.Press("id:open-activity")
	app.WaitFor("text:Old session", 10*time.Second)
}

func TestUserAdaptsShellAcrossMobilePadAndDesktopSizes(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses headless resizing across mobile, pad, and desktop tiers")
	}

	// Given an Android tablet running the local workspace.
	env := core.Environment{OS: core.OSAndroid, Idiom: core.IdiomTablet, ReduceMotion: true}
	app := nsgotest.Start(t, root,
		nsgotest.Size(800, 1280),
		nsgotest.Environment(env),
		nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}),
	)

	// When opened in portrait tablet (Pad tier), the 56pt icon rail shows and the warm canvas mounts.
	canvasID := app.WaitFor(workspaceView, 15*time.Second).ID
	app.WaitFor("id:pad-rail", 10*time.Second)
	if app.Exists("id:desktop-sidebar") {
		t.Fatal("Pad tier should not show the docked wide sidebar")
	}

	// Opening the left drawer in Pad tier shows the full sidebar with Bots and Settings.
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	app.WaitFor("id:sidebar-drawer", 10*time.Second)
	app.WaitFor("id:drawer-sidebar >> text:Dex", 10*time.Second)

	// When rotated to landscape tablet (Desktop tier), the drawer closes, the wide sidebar docks, and the canvas stays mounted.
	app.Resize(1280, 800)
	app.WaitForGone("id:sidebar-drawer", 10*time.Second)
	app.WaitForGone("id:pad-rail", 10*time.Second)
	app.WaitFor("id:desktop-sidebar >> text:Dex", 10*time.Second)
	if app.Find(workspaceView).ID != canvasID {
		t.Fatal("rotating from Pad to Desktop replaced the warm canvas")
	}

	// When resized to phone portrait (Mobile tier), both the rail and docked sidebar hide, and Back closes the drawer.
	app.Resize(393, 852)
	app.WaitForGone("id:desktop-sidebar", 10*time.Second)
	if app.Exists("id:pad-rail") {
		t.Fatal("Mobile tier should not show the Pad icon rail")
	}
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	app.WaitFor("id:drawer-sidebar >> text:Dex", 10*time.Second)
	app.Back()
	app.WaitForGone("id:sidebar-drawer", 10*time.Second)
	if app.Find(workspaceView).ID != canvasID {
		t.Fatal("resizing from Desktop to Mobile replaced the warm canvas")
	}

	// Phone landscape (width >= 640, height < 500) stays in Mobile tier rather than cramping a Pad rail.
	app.Resize(852, 393)
	if app.Exists("id:pad-rail") || app.Exists("id:desktop-sidebar") {
		t.Fatal("phone landscape should remain in Mobile tier")
	}
	if app.Find(workspaceView).ID != canvasID {
		t.Fatal("rotating phone to landscape replaced the warm canvas")
	}
}

func TestUserResizesAndTogglesTheMacSidebar(t *testing.T) {
	t.Setenv("DEX_DATA_DIR", t.TempDir())
	var storage core.Storage
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		storage = cx.Storage()
		if err := storage.SetItem(savedOriginKey, localWorkspaceTarget); err != nil {
			t.Fatal(err)
		}
		return root(cx)
	})
	// Given the Mac desktop shell with the docked sidebar and the warm Web canvas.
	app.WaitFor("id:desktop-sidebar", 15*time.Second)
	shell := app.Find("id:workspace-shell").ID
	canvas := app.WaitFor(workspaceView, 15*time.Second).ID
	sidebarWidth := func(want core.Points, saved string) {
		t.Helper()
		app.Advance(time.Second)
		if got := app.FindMounted("id:sidebar-slot").Frame.Size.Width; got != want {
			t.Fatalf("sidebar width = %v, want %v", got, want)
		}
		if got, _ := storage.GetItem(sidebarWidthKey); got != saved {
			t.Fatalf("saved sidebar width = %q, want %q", got, saved)
		}
		if app.Find("id:workspace-shell").ID != shell || app.FindMounted(workspaceView).ID != canvas {
			t.Fatal("changing the sidebar rebuilt the workspace shell or reloaded the Web canvas")
		}
	}

	// When the user drags the sidebar edge, then the sidebar follows the whole drag.
	app.Drag("id:sidebar-resize", core.Point{X: 60})
	sidebarWidth(300, "300")

	// When the user drags past the maximum, then the width stops there and the content keeps its room.
	app.Drag("id:sidebar-resize", core.Point{X: 200})
	sidebarWidth(360, "360")

	// When the user collapses and expands the sidebar, then it keeps the chosen width.
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	sidebarWidth(0, "360")
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	sidebarWidth(360, "360")
}

func TestUserSharesToTheChosenBotAfterTheCanvasIsReady(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless mobile share driver")
	}
	app := nsgotest.Start(t, root, nsgotest.Size(393, 852), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	app.WaitFor(workspaceView, 15*time.Second)
	app.ReceiveShare(core.SharedItem{Text: "Shared notes"})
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
	app.WaitFor("id:workspace-shell", 15*time.Second)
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
	mobile := nsgotest.Start(t, root, nsgotest.Size(393, 852), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, ReduceMotion: true}),
		nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget, appearanceKey: "light"}))
	mobile.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(mobile)
	mobile.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	mobile.WaitFor("id:drawer-settings", 10*time.Second)
	mobile.Press("id:drawer-settings")
	mobile.WaitFor("id:route-header >> text:Settings", 10*time.Second)
	mobile.WaitUntil(10*time.Second, func() bool { return webCommand(mobile, "dex-native-navigate", `"/settings/general"`) })
	mobile.Emit(workspaceView, "hostMessage", `{"op":"appearance","value":"dark"}`)
	if saved, _ := mobile.Storage().GetItem(appearanceKey); saved != "dark" || mobile.Appearance != core.AppearanceDark {
		t.Fatalf("mobile appearance = %v; saved = %q", mobile.Appearance, saved)
	}
}

func TestUserTogglesAndSyncsDesktopChatWidth(t *testing.T) {
	t.Parallel()
	app := startMacDesktop(t, root, nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}), nsgotest.Size(1120, 760))
	app.WaitFor("id:workspace-shell", 15*time.Second)
	app.WaitFor(workspaceView, 15*time.Second)
	app.WaitFor("id:bot-menu", 10*time.Second)
	embeddedReady(app)
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-chat-width", `"centered"`) })
	app.Press("id:bot-menu")
	app.WaitFor("id:open-automations", 10*time.Second)
	app.WaitFor("id:open-bot-settings", 10*time.Second)
	app.Press("id:toggle-chat-width")
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-chat-width", `"wide"`) })
	if saved, _ := app.Storage().GetItem(chatWidthKey); saved != chatWidthWide {
		t.Fatalf("saved chat width = %q", saved)
	}
	app.Emit(workspaceView, "hostMessage", `{"op":"chatWidth","value":"centered"}`)
	app.WaitUntil(10*time.Second, func() bool { saved, _ := app.Storage().GetItem(chatWidthKey); return saved == chatWidthCentered })

	// Narrowing to Pad and Mobile hides the checkbox, even when the Bot menu is open.
	for _, width := range []core.Points{820, 393} {
		app.Resize(width, 852)
		app.AccessibilityAction("id:bot-menu", core.ActionActivate)
		app.WaitFor("id:open-bot-settings", 10*time.Second)
		if app.Exists("id:toggle-chat-width") {
			t.Fatalf("width %v rendered desktop width control", width)
		}
		app.Key("Escape")
		app.WaitForGone("id:open-bot-settings", 10*time.Second)
	}

	restored := startMacDesktop(t, root, nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget, chatWidthKey: chatWidthWide}), nsgotest.Size(1120, 760))
	restored.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(restored)
	restored.WaitUntil(10*time.Second, func() bool { return webCommand(restored, "dex-native-chat-width", `"wide"`) })

	if nsgotest.Target() != "" {
		return
	}
	mobile := nsgotest.Start(t, root, nsgotest.Size(393, 852), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone}),
		nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	mobile.WaitFor(workspaceView, 15*time.Second)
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
	app.WaitFor("id:workspace-shell", 15*time.Second)
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	app.WaitFor("id:drawer-search", 10*time.Second)
	app.Press("id:drawer-search")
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
	for _, raw := range []string{"/bots", "/sessions", "/sessions?bot=default", "/b/default", "/b/default/s/9223372036854775807", "/board?bot=default", "/settings", "/settings/secrets?bot=default", "/integrations?section=mcp&target=default", "/integrations?section=plugins", "/board/results/run-123", "/artifacts", "/artifacts?artifact=id&bot=default&session=42&version=2"} {
		r, ok := parseNativeRoute(raw)
		if !ok || r.path() != raw {
			t.Errorf("parse %q = %q, %t", raw, r.path(), ok)
		}
	}
	for _, raw := range []string{"/b/default/artifacts?version=2&session=42&bot=default&artifact=id", "/artifacts?session=42&version=2&artifact=id&bot=default"} {
		const want = "/artifacts?artifact=id&bot=default&session=42&version=2"
		r, ok := parseNativeRoute(raw)
		if !ok || r.path() != want {
			t.Errorf("parse %q = %q, %t; want %s", raw, r.path(), ok, want)
		}
	}
	for _, raw := range []string{"//outside.test/settings", "https://outside.test/bots", "/b/default/s/-1", "/b/default/s/9223372036854775808", "/settings/%67eneral", "/board/results", "/b/../bot", "/settings/unknown"} {
		if _, ok := parseNativeRoute(raw); ok {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestParentRouteFollowsBotProfileDrilldown(t *testing.T) {
	t.Parallel()
	cases := []struct {
		route string
		want  string
	}{
		{"/b/default", ""},
		{"/b/default/s/42", "/b/default"},
		{"/b/default/bot", "/b/default"},
		{"/b/default/integrations", "/b/default/bot"},
		{"/b/default/secrets", "/b/default/bot"},
		{"/b/default/channels/telegram", "/b/default/bot"},
		{"/b/default/automations", "/b/default"},
		{"/b/default/automations/daily", "/b/default/automations"},
		{"/b/default/artifacts", ""},
		{"/artifacts", ""},
		{"/board", ""},
		{"/board/DEX-1", "/board"},
		{"/integrations", ""},
		{"/settings/secrets", ""},
	}
	for _, tc := range cases {
		r, ok := parseNativeRoute(tc.route)
		if !ok {
			t.Fatalf("parse %q failed", tc.route)
		}
		got := parentRoute(r, nativeRoute{}, nativeRoute{})
		if tc.want == "" {
			if got != nil {
				t.Errorf("parentRoute(%q) = %q, want nil", tc.route, got.path())
			}
			continue
		}
		if got == nil || got.path() != tc.want {
			t.Errorf("parentRoute(%q) = %v, want %q", tc.route, got, tc.want)
		}
	}
}

func TestUserOpensActivityOnBoardAndChatAtPhoneAndDesktopWidths(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless shell at two window sizes")
	}
	for _, width := range []core.Points{393, 1120} {
		// Given a signed-in window with a warm canvas.
		app := nsgotest.Start(t, root, nsgotest.Size(width, 852), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, ReduceMotion: true}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
		app.WaitFor(workspaceView, 15*time.Second)
		embeddedReady(app)
		embeddedRoute(app, "/b/default")
		// When Activity opens on Chat, and later Board.
		app.AccessibilityAction("id:open-activity", core.ActionActivate)
		app.WaitFor("id:all-sessions", 10*time.Second)
		if got := app.Exists("id:activity-sheet"); got != (width == 393) {
			t.Fatalf("width %v: Activity sheet = %v", width, got)
		}
		app.Back()
		app.WaitForGone("id:all-sessions", 10*time.Second)
		embeddedRoute(app, "/board")
		app.WaitFor("id:route-header >> text:Board", 10*time.Second)
		app.AccessibilityAction("id:open-activity", core.ActionActivate)
		app.WaitFor("id:all-sessions", 10*time.Second)
		app.AccessibilityAction("id:all-sessions", core.ActionActivate)
		app.WaitFor("id:sessions-view", 10*time.Second)
		// Then All sessions keeps Board as its source, even when the Bot filter changes.
		app.AccessibilityAction("id:sessions-bot-filter", core.ActionActivate)
		app.WaitFor("text:Dex · 1", 10*time.Second)
		app.Press("text:Dex · 1")
		app.Back()
		app.WaitFor("id:route-header >> text:Board", 10*time.Second)
	}
}

func TestUserOpensGlobalArtifactsFromSidebarRailDrawerAndSearch(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless shell resize driver")
	}
	app := nsgotest.Start(t, root, nsgotest.Size(1120, 760), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomTablet, ReduceMotion: true}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	canvas := app.WaitFor(workspaceView, 15*time.Second).ID
	embeddedReady(app)
	embeddedRoute(app, "/b/default")

	// Bot configuration still has its Bot menu, but no current Chat to list Artifacts for.
	embeddedRoute(app, "/b/default/bot")
	app.WaitFor("id:bot-menu", 10*time.Second)
	if app.Exists("id:open-artifacts") {
		t.Fatal("Bot settings showed the current-Chat Artifacts popover")
	}
	embeddedRoute(app, "/b/default")

	// A Web link from a Chat remembers that Chat, even with a legacy URL and reordered filters.
	const chat = "/b/default/s/42"
	embeddedRoute(app, chat)
	embeddedRoute(app, "/b/default/artifacts?version=2&session=42&artifact=example")
	app.WaitFor("id:route-header >> text:Artifacts", 10*time.Second)
	if !app.Find("id:desktop-sidebar >> id:sidebar-artifacts").Props.Selected {
		t.Fatal("filtered Artifacts route did not select the Artifacts destination")
	}
	// Switching versions or filters within Artifacts preserves the entry's Chat parent.
	embeddedRoute(app, "/artifacts?version=3&artifact=example")
	app.WaitFor("id:artifacts-back-to-chat", 10*time.Second)
	app.Back()
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-navigate", strconv.Quote(chat)) })
	// An old route report cannot clear the pending Chat navigation.
	embeddedRoute(app, "/artifacts?artifact=example&session=42&version=2")
	embeddedRoute(app, chat)
	app.WaitFor("id:open-artifacts", 10*time.Second)

	// Explicit global navigation clears the Chat parent, even if the URL does not change.
	embeddedRoute(app, "/artifacts")
	app.WaitFor("id:route-header >> text:Artifacts", 10*time.Second)
	before := webCommandCount(app, "dex-native-navigate", strconv.Quote(chat))
	app.Press("id:desktop-sidebar >> id:sidebar-artifacts")
	app.WaitForGone("id:artifacts-back-to-chat", 10*time.Second)
	app.Back()
	app.Find("id:route-header >> text:Artifacts")
	if webCommandCount(app, "dex-native-navigate", strconv.Quote(chat)) != before {
		t.Fatal("opening top-level Artifacts kept a stale Chat Back target")
	}

	// All other entry points open the same global route in the same canvas.
	open := func(selectArtifacts func()) {
		app.WaitFor("id:open-artifacts", 10*time.Second)
		before := webCommandCount(app, "dex-native-navigate", `"/artifacts"`)
		selectArtifacts()
		app.WaitUntil(10*time.Second, func() bool { return webCommandCount(app, "dex-native-navigate", `"/artifacts"`) > before })
		embeddedRoute(app, "/artifacts")
		app.WaitFor("id:route-header >> text:Artifacts", 10*time.Second)
		if app.Find(workspaceView).ID != canvas {
			t.Fatal("using global navigation replaced the workspace canvas")
		}
		embeddedRoute(app, chat)
	}
	embeddedRoute(app, chat)
	app.Resize(800, 760)
	open(func() { app.Press("id:rail-artifacts") })
	app.Resize(393, 852)
	open(func() {
		app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
		app.WaitFor("id:sidebar-drawer", 10*time.Second)
		app.Press("id:drawer-sidebar >> id:sidebar-artifacts")
		app.WaitForGone("id:sidebar-drawer", 10*time.Second)
	})
	open(func() {
		app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
		app.Press("id:drawer-search")
		app.WaitFor("id:command-search", 10*time.Second)
		app.Type("id:command-search", "Artifacts")
		app.WaitFor("id:command-search >> role:option Artifacts", 10*time.Second)
		app.Submit("id:command-search")
	})
}

func TestUserOnlyEnablesArtifactPreviewOnTheVisibleConfirmedCanvasRoute(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless mobile shell")
	}
	app := nsgotest.Start(t, root, nsgotest.Size(393, 852), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, ReduceMotion: true}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	canvas := app.WaitFor(workspaceView, 15*time.Second).ID
	const event = "dex-native-artifact-preview-route"
	const main = `"/b/default"`
	const oldHref = "/b/default/s/42"
	allSessions := func() {
		t.Helper()
		app.AccessibilityAction("id:open-activity", core.ActionActivate)
		app.WaitFor("id:all-sessions", 10*time.Second)
		app.AccessibilityAction("id:all-sessions", core.ActionActivate)
		app.WaitFor("id:sessions-view", 10*time.Second)
		app.WaitForGone(workspaceView, 10*time.Second)
	}

	// The initial ready and route reports may arrive while All sessions hides the warm canvas.
	allSessions()
	embeddedReady(app)
	embeddedRoute(app, "/b/default")
	if webCommand(app, event, main) {
		t.Fatal("the initial hidden canvas briefly enabled preview")
	}

	// Returning to the same warm route enables it, and hiding it withdraws that permission.
	app.Back()
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, event, main) })
	embeddedRoute(app, oldHref)
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, event, strconv.Quote(oldHref)) })
	before := webCommandCount(app, event, "null")
	allSessions()
	app.WaitUntil(10*time.Second, func() bool { return webCommandCount(app, event, "null") > before })

	// Selecting a different route from the drawer reveals the canvas, but must not wake its old Chat.
	beforeMain := webCommandCount(app, event, main)
	beforeOld := webCommandCount(app, event, strconv.Quote(oldHref))
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	app.WaitFor("id:drawer-sidebar", 10*time.Second)
	app.Press("id:drawer-sidebar >> text:Dex")
	app.WaitFor(workspaceView, 10*time.Second)
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-navigate", main) })
	embeddedRoute(app, oldHref)
	if webCommandCount(app, event, main) != beforeMain || webCommandCount(app, event, strconv.Quote(oldHref)) != beforeOld {
		t.Fatal("preview re-enabled before the visible destination was acknowledged")
	}
	embeddedRoute(app, "/b/default")
	app.WaitUntil(10*time.Second, func() bool { return webCommandCount(app, event, main) > beforeMain })
	if app.Find(workspaceView).ID != canvas {
		t.Fatal("preview visibility coordination replaced the warm workspace canvas")
	}
}

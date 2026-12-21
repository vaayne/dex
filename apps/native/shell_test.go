package main

import (
	"net/http"
	"path/filepath"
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
	var previewID string
	seed := func(cx *core.Scope) core.Node {
		dir := filepath.Join(cx.DataDir(), "dex")
		previewID, _ = writeSessionVersionNote(t, dir, "default", 42, "preview.html")
		writeNoteVersionWithSession(t, dir, previewID, 1, "default", 42, "preview.html", "<!doctype html><h1>Offline report</h1>")
		return root(cx)
	}
	app := nsgotest.Start(t, seed, nsgotest.Size(393, 852), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, ReduceMotion: true}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	readyNavigation(t, app)
	app.WaitFor("id:bot-default", 15*time.Second)
	app.Press("id:bot-default")
	expectNativeRoute(t, app, `{"action":"openSession","botId":"default"}`, "/b/default")
	id := app.WaitFor(workspaceView, 15*time.Second).ID
	const canvasVisible = "dex-native-canvas-visible"
	embeddedReady(app)
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, canvasVisible, "true") })
	embeddedRoute(app, "/b/default")
	app.WaitFor("id:route-header >> text:Dex", 10*time.Second)

	app.Back()
	app.PullToRefresh("id:bots-view")
	if app.FindMounted(workspaceView).ID != id || !webCommand(app, "dex-native-action", `{"action":"refreshNavigation"}`) {
		t.Fatal("pull to refresh must update data in the existing canvas")
	}
	app.SelectTab("id:tab-bar", 3)
	embeddedRoute(app, "/settings")
	app.WaitFor("id:route-header >> text:Settings", 10*time.Second)
	if !webCommand(app, "dex-native-action", `{"action":"settings"}`) {
		t.Fatal("missing Settings action")
	}
	embeddedRoute(app, "/settings")

	app.SelectTab("id:tab-bar", 0)
	expectNativeRoute(t, app, `{"action":"bots"}`, "/bots")
	app.Press("id:bot-default")
	expectNativeRoute(t, app, `{"action":"openSession","botId":"default"}`, "/b/default")
	app.WaitFor("id:route-header >> text:Dex", 10*time.Second)
	embeddedRoute(app, "/b/default")
	if app.Find(workspaceView).ID != id {
		t.Fatal("navigating via the tabs replaced the canvas")
	}

	app.Press("id:bot-header-menu")
	app.Press("id:sessions-sheet >> id:sheet-all-sessions")
	expectNativeRoute(t, app, `{"action":"sessions"}`, "/sessions")
	app.WaitFor("id:sessions-view", 10*time.Second)
	app.WaitForGone(workspaceView, 10*time.Second)
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, canvasVisible, "false") })
	if app.FindMounted(workspaceView).ID != id {
		t.Fatal("Sessions replaced the canvas")
	}
	// The hidden canvas cannot navigate the native page.
	embeddedRoute(app, "/b/default")
	app.Find("id:sessions-view")
	beforeReturn := webCommandCount(app, "dex-native-navigate", `"/b/default"`)
	beforeVisible := webCommandCount(app, canvasVisible, "true")
	app.Back()
	app.WaitFor(workspaceView, 10*time.Second)
	app.WaitUntil(10*time.Second, func() bool { return webCommandCount(app, canvasVisible, "true") > beforeVisible })
	if webCommandCount(app, "dex-native-navigate", `"/b/default"`) != beforeReturn {
		t.Fatal("returning to Main navigated the canvas again")
	}
	embeddedRoute(app, "/b/default/s/42")
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":"/b/default/s/42","title":"Workshop notes","main":false}`)
	app.WaitFor("id:route-header >> text:Workshop notes", 10*time.Second)
	app.Press("id:bot-header-menu")
	app.Press("id:sessions-sheet >> id:sheet-all-sessions")
	expectNativeRoute(t, app, `{"action":"sessions"}`, "/sessions")
	app.WaitFor("id:sessions-view", 10*time.Second)
	app.Back()
	app.WaitFor("id:route-header >> text:Workshop notes", 10*time.Second)
	if app.Find(workspaceView).ID != id {
		t.Fatal("returning to the child session replaced the canvas")
	}

	// Session 42 has 0 artifacts, and the Session artifacts trigger stays always visible on chat routes.
	app.WaitFor("id:open-artifacts", 10*time.Second)
	embeddedRoute(app, "/artifacts")
	app.WaitFor("id:route-header >> text:Artifacts", 10*time.Second)
	if app.Find(workspaceView).ID != id {
		t.Fatal("opening Artifacts replaced the canvas")
	}
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedOverlay","open":true}`)
	app.Press("id:mobile-back")
	app.WaitUntil(time.Second, func() bool { return webCommand(app, "dex-native-back", "true") })
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedOverlay","open":false}`)
	app.Back()
	app.WaitUntil(time.Second, func() bool { return webCommand(app, "dex-native-navigate", `"/b/default/s/42"`) })
	embeddedRoute(app, "/b/default/s/42")
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":"/b/default/s/42","title":"Workshop notes","main":false}`)
	app.WaitFor("id:route-header >> text:Workshop notes", 10*time.Second)

	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedOverlay","open":true}`)
	app.Emit(workspaceView, "hostMessage", `{"op":"previewArtifact","version":1,"artifactId":`+strconv.Quote(previewID)+`}`)
	app.WaitFor("id:dex-artifact-preview", 10*time.Second)
	app.Back()
	app.WaitForGone("id:artifact-preview-dialog", 10*time.Second)
	if webCommandCount(app, "dex-native-back", "true") != 1 {
		t.Fatal("Back reached the Web overlay while the native viewer was open")
	}

	app.Back()
	app.WaitUntil(10*time.Second, func() bool { return webCommandCount(app, "dex-native-back", "true") == 2 })
	app.Find("id:route-header >> text:Workshop notes")
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedOverlay","open":false}`)
	app.Back()
	app.WaitFor("id:route-header >> text:Dex", 10*time.Second)
	if app.Exists("id:route-header >> text:Workshop notes") {
		t.Fatal("Back did not return to Main Chat")
	}
}

func TestUserOpensSettingsIndexFromEmbeddedPaneAndReturnsToIt(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless mobile shell")
	}
	// Given the warm embedded canvas on a chat page.
	app := nsgotest.Start(t, root, nsgotest.Size(393, 852), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, ReduceMotion: true}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	readyNavigation(t, app)
	app.WaitFor("id:bot-default", 15*time.Second)
	app.Press("id:bot-default")
	expectNativeRoute(t, app, `{"action":"openSession","botId":"default"}`, "/b/default")
	app.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(app)
	embeddedRoute(app, "/b/default")
	app.WaitFor("id:route-header >> text:Dex", 10*time.Second)

	// When the pane reports the Settings index, the native shell follows it.
	embeddedRoute(app, "/settings")
	app.WaitFor("id:route-header >> text:Settings", 10*time.Second)

	// When the user opens a Settings subpage and presses Back, they return to the index.
	embeddedRoute(app, "/settings/providers")
	app.WaitFor("id:route-header >> text:Providers", 10*time.Second)
	app.WaitFor("id:mobile-back >> text:Settings", 10*time.Second)
	app.Press("id:mobile-back")
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-navigate", `"/settings"`) })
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

	// A child Session selects its own recent row.
	id := strconv.FormatInt(session.Id, 10)
	path := "/b/default/s/" + id
	embeddedRoute(app, path)
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":`+strconv.Quote(path)+`,"title":"Old session","main":false}`)
	app.WaitFor("id:route-header >> text:Old session", 10*time.Second)
	model := sampleNavigation(t)
	model.SessionGroups[0].Sessions[0].ID = session.Id
	model.SessionGroups[0].Sessions[0].Title = "Old session"
	sendNavigation(t, app, model)
	app.WaitFor(sidebar+"id:session-default-"+id, 10*time.Second)
	if !app.Find(sidebar + "id:session-default-" + id).Props.Selected {
		t.Fatal("the current Session row is not selected")
	}
	embeddedRoute(app, "/board")
	app.WaitFor(sidebar+"text:Old session", 10*time.Second)
}

func TestUserSeesOneAndroidDestinationForAllSessions(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses headless Android windows")
	}
	for _, tc := range []struct {
		name          string
		idiom         core.Idiom
		width, height core.Points
	}{
		{"phone", core.IdiomPhone, 393, 852},
		{"rail", core.IdiomTablet, 800, 1280},
		{"collapsed-drawer", core.IdiomTablet, 1280, 800},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given Main Chat on a phone or a tablet with a visible Rail.
			env := core.Environment{OS: core.OSAndroid, Idiom: tc.idiom, ReduceMotion: true}
			app := nsgotest.Start(t, root, nsgotest.Size(tc.width, tc.height), nsgotest.Environment(env), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
			readyNavigation(t, app)
			entry := "id:rail-sessions"
			if tc.idiom == core.IdiomPhone {
				app.Press("id:bot-default")
				expectNativeRoute(t, app, `{"action":"openSession","botId":"default"}`, "/b/default")
				embeddedRoute(app, "/b/default")
				entry = "id:bot-header-menu"
			} else if tc.name == "collapsed-drawer" {
				app.Press("id:collapse-drawer")
			}
			checkSelection := func(page, want string) {
				t.Helper()
				if tc.idiom == core.IdiomPhone {
					props := app.FindMounted("id:tab-bar").NativeProps
					items, _ := props["items"].([]any)
					if len(items) != 4 || items[0].(map[string]any)["title"] != "Bots" || props["selectedIndex"] != float64(0) {
						t.Errorf("%s: expected Bots in the four-item bar, got %d items and index %v", page, len(items), props["selectedIndex"])
					}
					return
				}
				var selected []string
				for _, id := range []string{"bots", "board", "integrations", "settings", "sessions"} {
					if app.Find("id:rail-" + id).Props.Selected {
						selected = append(selected, id)
					}
				}
				if len(selected) != 1 || selected[0] != want {
					t.Errorf("%s: Rail selected %v, want only %s", page, selected, want)
				}
			}
			checkSelection("Chat", "bots")
			// When All sessions opens the global list and the user filters by Bot.
			app.Press(entry)
			app.Press("id:sessions-sheet >> id:sheet-all-sessions")
			expectNativeRoute(t, app, `{"action":"sessions"}`, "/sessions")
			app.Find("id:sessions-view")
			checkSelection("All sessions", "sessions")
			app.AccessibilityAction("id:sessions-bot-filter", core.ActionActivate)
			app.Press("role:menuitem Dex")
			expectNativeRoute(t, app, `{"action":"openAllSessions","botId":"default"}`, "/sessions?bot=default")
			checkSelection("Filtered sessions", "sessions")
			// Then system Back restores the Chat and its single destination.
			app.Back()
			app.Find("id:route-header >> text:Dex")
			checkSelection("Back", "bots")
		})
	}
}

func TestUserReturnsToTheAndroidSessionFromBotSettingsAndBoard(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses headless Android windows")
	}
	for _, tc := range []struct {
		name          string
		idiom         core.Idiom
		width, height core.Points
	}{
		{"phone", core.IdiomPhone, 393, 852},
		{"rail", core.IdiomTablet, 800, 1280},
		{"drawer", core.IdiomTablet, 1280, 800},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given the same workspace in each Android layout.
			env := core.Environment{OS: core.OSAndroid, Idiom: tc.idiom, ReduceMotion: true}
			app := nsgotest.Start(t, root, nsgotest.Size(tc.width, tc.height), nsgotest.Environment(env), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
			readyNavigation(t, app)
			switch tc.name {
			case "phone":
				app.Press("id:bot-default")
				expectNativeRoute(t, app, `{"action":"openSession","botId":"default"}`, "/b/default")
				embeddedRoute(app, "/b/default")
				if items, _ := app.FindMounted("id:tab-bar").NativeProps["items"].([]any); len(items) != 4 {
					t.Fatalf("Chat has %d navigation destinations, want four", len(items))
				}
				app.Press("id:bot-header-menu")
			case "rail":
				for _, id := range []string{"bots", "board", "integrations", "settings"} {
					app.Find("id:rail-" + id)
				}
				app.Press("id:open-drawer")
				app.Find("id:drawer-sidebar >> id:sidebar-sessions")
				app.Back()
				app.Press("id:rail-sessions")
			case "drawer":
				app.Find("id:workspace-bots")
				app.Find("id:sidebar-main")
				app.Press("id:collapse-drawer")
				app.Find("id:rail-sessions")
				app.Press("id:open-drawer")
			}
			if tc.name != "drawer" {
				sheet := app.Find("id:sessions-sheet").WindowFrame()
				if sheet.Origin.Y <= 0 || sheet.Origin.Y+sheet.Size.Height != tc.height {
					t.Fatalf("Sessions must open at the bottom: %+v", sheet)
				}
				app.Find("id:sessions-sheet >> id:new-isolated-session")
				app.Type("id:sheet-search", "Review")
				app.Press("id:sheet-sessions >> text:Review")
			} else {
				app.Press("id:desktop-sidebar >> text:Review")
			}
			const session = "/b/default/s/2"
			if !webCommand(app, "dex-native-action", `{"action":"openSession","botId":"default","sessionId":2}`) {
				t.Fatal("missing Review session action")
			}
			embeddedRoute(app, session)
			app.Find("id:route-header >> text:Review")
			app.Emit(workspaceView, "hostMessage", `{"op":"embeddedDesktop","route":"/b/default/s/2","available":true,"runnerName":"Netcup"}`)
			right := app.Find("id:route-header").WindowFrame()
			for _, id := range []string{"open-artifacts", "toggle-runner-desktop", "chat-more"} {
				frame := app.Find("id:" + id).WindowFrame()
				if frame.Origin.X < right.Origin.X+right.Size.Width || frame.Origin.X+frame.Size.Width > tc.width || frame.Size.Width < 48 || frame.Size.Height < 48 {
					t.Fatalf("%s action outside header or too small: %+v", id, frame)
				}
				right = frame
			}
			// When More opens Bot settings, each system Back must request the next parent.
			backTo := func(path string) {
				t.Helper()
				before := webCommandCount(app, "dex-native-navigate", strconv.Quote(path))
				app.Back()
				app.WaitUntil(time.Second, func() bool { return webCommandCount(app, "dex-native-navigate", strconv.Quote(path)) > before })
				embeddedRoute(app, path)
			}
			app.Press("id:chat-more")
			app.Press("id:bot-menu-settings")
			if !webCommand(app, "dex-native-action", `{"action":"openBotSettings","botId":"default"}`) {
				t.Fatal("missing Bot settings action")
			}
			embeddedRoute(app, "/b/default/bot")
			embeddedRoute(app, "/b/default/integrations")
			backTo("/b/default/bot")
			backTo(session)
			// Then Back closes the Board overlay before returning to this same Session.
			switch tc.name {
			case "phone":
				app.SelectTab("id:tab-bar", 1)
			case "rail":
				app.Press("id:rail-board")
			case "drawer":
				app.Press("id:workspace-board")
			}
			if !webCommand(app, "dex-native-action", `{"action":"board"}`) {
				t.Fatal("missing Board action")
			}
			embeddedRoute(app, "/board")
			app.Emit(workspaceView, "hostMessage", `{"op":"embeddedOverlay","open":true}`)
			app.Back()
			app.WaitUntil(time.Second, func() bool { return webCommand(app, "dex-native-back", "true") })
			app.Find("id:route-header >> text:Board")
			app.Emit(workspaceView, "hostMessage", `{"op":"embeddedOverlay","open":false}`)
			backTo(session)

			env.FontScale = 2.3
			app.SetEnvironment(env)
			title := app.Find("id:route-header").WindowFrame()
			header := app.Find("id:chat-more").WindowFrame()
			if title.Origin.Y < header.Origin.Y || title.Origin.Y+title.Size.Height > header.Origin.Y+header.Size.Height {
				t.Fatalf("large Session title outside the toolbar: %+v", title)
			}
		})
	}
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

	readyNavigation(t, app)
	canvasID := app.WaitFor(workspaceView, time.Second).ID
	app.WaitFor("id:pad-rail", time.Second)
	app.Press("id:rail-sessions")
	app.WaitFor("id:sessions-sheet >> text:Review", time.Second)
	app.Back()
	app.WaitForGone("id:sessions-sheet", time.Second)
	if len(app.QueryMounted("id:tab-bar")) != 0 {
		t.Fatal("unexpected Pad tab bar")
	}
	// Resize to the docked desktop sidebar.
	app.Resize(1280, 800)
	app.WaitForGone("id:sidebar-drawer", 10*time.Second)
	app.WaitForGone("id:pad-rail", 10*time.Second)
	app.WaitFor("id:sidebar-bots >> text:Dex", 10*time.Second)
	if app.Find(workspaceView).ID != canvasID {
		t.Fatal("rotating from Pad to Desktop replaced the warm canvas")
	}

	// When resized to phone portrait (Mobile tier), both the rail and docked sidebar hide, and Back returns to Bots.
	app.Resize(393, 852)
	app.WaitForGone("id:desktop-sidebar", 10*time.Second)
	if app.Exists("id:pad-rail") {
		t.Fatal("Mobile tier should not show the Pad icon rail")
	}
	app.Back()
	app.SelectTab("id:tab-bar", 1)
	embeddedRoute(app, "/board")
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
	app.WaitFor("id:workspace-shell", 15*time.Second)
	app.ReceiveShare(core.SharedItem{Text: "Shared notes"})
	app.FindMounted(workspaceView)
	const draft = `{"botId":"default","text":"Shared notes"}`
	if webCommand(app, "dex-native-share", draft) {
		t.Fatal("sent a share before the canvas was ready")
	}
	readyNavigation(t, app)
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
	readyNavigation(t, app)
	selectPage("Settings")
	expectNativeRoute(t, app, `{"action":"settings"}`, "/settings")
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-navigate", `"/settings/general"`) })
	// A late report from the cold-start Chat cannot replace the selected Settings page.
	embeddedRoute(app, "/b/default")
	app.Find("id:route-header >> text:Settings")
	embeddedRoute(app, "/settings/general")
	embeddedRoute(app, "/settings/runners")
	app.Find("id:route-header >> text:Settings")
	app.ChooseMenu("Dex", "Settings…")
	expectNativeRoute(t, app, `{"action":"settings"}`, "/settings")
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-navigate", `"/settings/general"`) })
	if app.FindMounted(workspaceView).ID != initial {
		t.Fatal("Settings unmounted the canvas")
	}
	embeddedRoute(app, "/settings/general")
	selectPage("Settings")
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
	sendNavigation(t, app, sampleNavigation(t))
	app.Press("id:workspace-settings")
	expectNativeRoute(t, app, `{"action":"settings"}`, "/settings")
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
	readyNavigation(t, mobile)
	mobile.WaitFor("id:bot-default", 15*time.Second)
	mobile.SelectTab("id:tab-bar", 3)
	embeddedRoute(mobile, "/settings")
	mobile.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(mobile)
	mobile.WaitFor("id:route-header >> text:Settings", 10*time.Second)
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
	embeddedReady(app)
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-chat-width", `"centered"`) })
	// Wide reading width now lives in Settings -> General and syncs via hostMessage.
	if app.Exists("id:bot-menu") {
		t.Fatal("chat header still renders removed bot-menu")
	}
	app.Emit(workspaceView, "hostMessage", `{"op":"chatWidth","value":"wide"}`)
	app.WaitUntil(10*time.Second, func() bool { saved, _ := app.Storage().GetItem(chatWidthKey); return saved == chatWidthWide })
	app.Emit(workspaceView, "hostMessage", `{"op":"chatWidth","value":"centered"}`)
	app.WaitUntil(10*time.Second, func() bool { saved, _ := app.Storage().GetItem(chatWidthKey); return saved == chatWidthCentered })

	restored := startMacDesktop(t, root, nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget, chatWidthKey: chatWidthWide}), nsgotest.Size(1120, 760))
	restored.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(restored)
	restored.WaitUntil(10*time.Second, func() bool { return webCommand(restored, "dex-native-chat-width", `"wide"`) })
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
	app.Press("id:mobile-search")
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
	for _, raw := range []string{"/bots", "/sessions", "/sessions?bot=default", "/b/default", "/b/default/s/9223372036854775807", "/board?bot=default", "/settings", "/settings/secrets?bot=default", "/integrations?section=mcp&target=default", "/integrations?section=plugins", "/artifacts", "/artifacts?artifact=id&bot=default&session=42&version=2"} {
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
	for _, raw := range []string{"//outside.test/settings", "https://outside.test/bots", "/b/default/s/-1", "/b/default/s/9223372036854775808", "/settings/%67eneral", "/b/../bot", "/settings/unknown"} {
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
		{"/b/default/automations", ""},
		{"/automations", ""},
		{"/b/default/automations/daily", "/automations?bot=default"},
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
		got := parentRoute(r, nil, nativeRoute{}, chatHeaderMeta{})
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

	childRoute := nativeRoute{kind: routeChat, botID: "coder", sessionID: 42}
	if got := parentRoute(childRoute, nil, nativeRoute{}, chatHeaderMeta{
		channel: "web", parentID: 7, parentBotID: "default",
	}); got == nil || got.path() != "/b/default/s/7" {
		t.Errorf("switchable child parentRoute = %v, want /b/default/s/7", got)
	}
	if got := parentRoute(childRoute, nil, nativeRoute{}, chatHeaderMeta{
		channel: "web", parentID: 7, parentBotID: "default", parentMain: true,
	}); got == nil || got.path() != "/b/default" {
		t.Errorf("main parent child parentRoute = %v, want /b/default", got)
	}
	if got := parentRoute(childRoute, nil, nativeRoute{}, chatHeaderMeta{
		channel: "automation", parentID: 7, parentBotID: "default",
	}); got == nil || got.path() != "/b/coder" {
		t.Errorf("automation child parentRoute = %v, want /b/coder", got)
	}
}

func TestBotHeaderMenuAndChatHeaderActionsAcrossTiers(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses headless resize across desktop, pad, and mobile")
	}
	client := startNativeTestHTTP(t)
	app := desktopTestWorkspace(t, client)
	app.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(app)
	embeddedRoute(app, "/b/default")

	// Desktop Chat header shows More, 0-state Session artifacts, Wide width toggle.
	app.WaitFor("id:chat-more", 10*time.Second)
	app.WaitFor("id:open-artifacts", 10*time.Second)
	app.WaitFor("id:toggle-chat-width", 10*time.Second)
	if app.Exists("id:toggle-runner-desktop") {
		t.Fatal("Remote desktop action should stay hidden until the pane reports it available")
	}

	// The pane reports its Runner desktop in the session action area; pressing
	// it sends the toggle command back to the pane instead of opening anything here.
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedDesktop","route":"/b/default","available":true,"open":false,"runnerName":"Netcup"}`)
	app.WaitFor("id:toggle-runner-desktop", 10*time.Second)
	// Icon-only like the Web header entry: no visible Runner name or
	// "Remote desktop" text; both live in the accessibility label/tooltip.
	if app.Exists("id:toggle-runner-desktop >> text:Netcup") || app.Exists("id:toggle-runner-desktop >> text:Remote desktop") {
		t.Fatal("Remote desktop action should show the Monitor icon only, without visible text")
	}
	if !app.Exists("role:button Remote desktop: Netcup") {
		t.Fatal("Remote desktop action should keep its accessible name")
	}
	app.AccessibilityAction("id:toggle-runner-desktop", core.ActionActivate)
	app.WaitUntil(10*time.Second, func() bool {
		return webCommand(app, "dex-native-desktop-toggle", "true")
	})

	model := sampleNavigation(t)
	model.Artifacts = []navigationArtifact{}
	sendNavigation(t, app, model)
	app.AccessibilityAction("id:open-artifacts", core.ActionActivate)
	app.WaitFor("id:artifacts-popover >> text:No artifacts in this session yet.", 10*time.Second)
	app.Back()
	app.WaitForGone("id:artifacts-popover", 10*time.Second)

	// Wide reading width toggle flips dex.chat.width between wide and centered.
	app.AccessibilityAction("id:toggle-chat-width", core.ActionActivate)
	app.WaitUntil(10*time.Second, func() bool {
		saved, _ := app.Storage().GetItem(chatWidthKey)
		return saved == chatWidthWide
	})
	app.AccessibilityAction("id:toggle-chat-width", core.ActionActivate)
	app.WaitUntil(10*time.Second, func() bool {
		saved, _ := app.Storage().GetItem(chatWidthKey)
		return saved == chatWidthCentered
	})

	// Pad and Mobile tiers hide toggle-chat-width while keeping More and open-artifacts.
	app.Resize(800, 760)
	app.WaitFor("id:pad-rail", 10*time.Second)
	if app.Exists("id:toggle-chat-width") {
		t.Fatal("Pad tier should hide toggle-chat-width")
	}
	app.WaitFor("id:chat-more", 10*time.Second)
	app.WaitFor("id:open-artifacts", 10*time.Second)
	app.WaitFor("id:toggle-runner-desktop", 10*time.Second)

	app.Resize(393, 852)
	app.WaitForGone("id:pad-rail", 10*time.Second)
	if app.Exists("id:toggle-chat-width") {
		t.Fatal("Mobile tier should hide toggle-chat-width")
	}
	app.WaitFor("id:chat-more", 10*time.Second)
	app.WaitFor("id:open-artifacts", 10*time.Second)
	app.WaitFor("id:toggle-runner-desktop", 10*time.Second)
	if got := app.FindMounted("id:toggle-runner-desktop").Frame.Size; got.Width < 44 || got.Height < 44 {
		t.Fatalf("mobile Remote desktop action size = %+v, want at least 44x44", got)
	}

	// Back to Desktop: More navigates to Bot settings and hides chat actions there.
	app.Resize(1120, 760)
	app.WaitFor("id:desktop-sidebar", 10*time.Second)
	app.Press("id:chat-more")
	app.WaitFor("id:bot-menu-settings", 10*time.Second)
	app.Press("id:bot-menu-settings")
	if !webCommand(app, "dex-native-action", `{"action":"openBotSettings","botId":"default"}`) {
		t.Fatal("missing Settings action")
	}
	embeddedRoute(app, "/b/default/bot")
	if app.Exists("id:new-isolated-session") || app.Exists("id:open-artifacts") || app.Exists("id:toggle-chat-width") || app.Exists("id:toggle-runner-desktop") {
		t.Fatal("Bot settings page should not render chat header actions")
	}

	// Back returns to Chat where More also opens All sessions.
	app.Press("id:mobile-back")
	embeddedRoute(app, "/b/default")
	app.Press("id:chat-more")
	app.WaitFor("id:bot-menu-all-sessions", 10*time.Second)
	app.Press("id:bot-menu-all-sessions")
	expectNativeRoute(t, app, `{"action":"openAllSessions","botId":"default"}`, "/sessions?bot=default")
	app.WaitFor("id:sessions-view", 10*time.Second)
}

func TestUserOpensSessionsOnBoardAndChatAtPhoneAndDesktopWidths(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless shell at two window sizes")
	}
	for _, width := range []core.Points{393, 1120} {
		// Given a signed-in window with a warm canvas.
		app := nsgotest.Start(t, root, nsgotest.Size(width, 852), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, ReduceMotion: true}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
		readyNavigation(t, app)
		if width == 393 {
			app.WaitFor("id:bot-default", 15*time.Second)
			app.Press("id:bot-default")
			expectNativeRoute(t, app, `{"action":"openSession","botId":"default"}`, "/b/default")
		}
		app.WaitFor(workspaceView, 30*time.Second)
		embeddedReady(app)
		embeddedRoute(app, "/b/default")
		if width == 393 {
			if app.Exists("id:open-activity") {
				t.Fatal("phone has an Activity button outside the drawer")
			}
			app.Press("id:bot-header-menu")
			app.WaitFor("id:sessions-sheet >> id:sheet-all-sessions", 10*time.Second)
			app.Back()
			app.WaitForGone("id:sessions-sheet", 10*time.Second)
		} else {
			app.WaitFor("id:sidebar-all-sessions", 10*time.Second)
			if app.Exists("id:open-activity") || app.Exists("id:right-panel") {
				t.Fatal("desktop has an Activity control outside the sidebar")
			}
		}
		embeddedRoute(app, "/board")
		app.WaitFor("id:route-header >> text:Board", 10*time.Second)
		if width == 393 {
			app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
			app.Press("id:drawer-sidebar >> id:sidebar-all-sessions")
		} else {
			app.Press("id:sidebar-all-sessions")
		}
		expectNativeRoute(t, app, `{"action":"sessions"}`, "/sessions")
		app.WaitFor("id:sessions-view", 10*time.Second)
		// Then All sessions keeps Board as its source, even when the Bot filter changes.
		app.AccessibilityAction("id:sessions-bot-filter", core.ActionActivate)
		app.Press("role:menuitem Dex")
		expectNativeRoute(t, app, `{"action":"openAllSessions","botId":"default"}`, "/sessions?bot=default")
		app.Back()
		app.WaitFor("id:route-header >> text:Board", 10*time.Second)
	}
}

func TestChatHeaderMetaBoundaryValidationAndArtifactsRoutePath(t *testing.T) {
	t.Parallel()
	meta := chatHeaderMetaFromMessage(hostMessage{
		Channel:       "automation",
		AutomationID:  "../evil",
		ParentBotID:   "a/b",
		ParentID:      -5,
		ParentBotName: "Dex",
		TaskKey:       "../bad",
		TaskTitle:     "Bad",
	})
	if meta.automationID != "" || meta.parentBotID != "" || meta.parentID != 0 || meta.taskKey != "" || meta.taskTitle != "" {
		t.Fatalf("invalid segments were not cleared: %+v", meta)
	}
	nonTaskKey := chatHeaderMetaFromMessage(hostMessage{TaskKey: "X-1", TaskTitle: "Wrong prefix"})
	if nonTaskKey.taskKey != "" || nonTaskKey.taskTitle != "" {
		t.Fatalf("non-T- taskKey was not rejected: %+v", nonTaskKey)
	}
	badParentBot := chatHeaderMetaFromMessage(hostMessage{
		Channel:     "web",
		ParentBotID: "../evil",
		ParentID:    12,
	})
	if badParentBot.parentBotID != "" || badParentBot.parentID != 0 || badParentBot.hasSwitchableParent() {
		t.Fatalf("invalid parentBotId must also clear parentID: %+v", badParentBot)
	}
	valid := chatHeaderMetaFromMessage(hostMessage{
		Channel:      "web",
		AutomationID: "daily-1",
		ParentBotID:  "default",
		ParentID:     12,
		ParentTitle:  "Parent chat",
		TaskKey:      "T-57",
		TaskTitle:    "ACL cleanup",
	})
	if valid.automationID != "daily-1" || valid.parentBotID != "default" || valid.parentID != 12 || valid.taskKey != "T-57" || valid.taskTitle != "ACL cleanup" {
		t.Fatalf("valid segments were lost: %+v", valid)
	}
	if got := artifactsRoutePath("default", "", 0); got != "/artifacts?bot=default" {
		t.Fatalf("all artifacts path = %q, want /artifacts?bot=default", got)
	}
	if got := artifactsRoutePath("", "art-1", 42); got != "/artifacts?artifact=art-1&session=42" {
		t.Fatalf("item artifact path = %q, want /artifacts?artifact=art-1&session=42", got)
	}
}

func TestEmbeddedChatHeaderMetadataBadgesAndParentNavigation(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless shell at desktop and mobile widths")
	}

	// Desktop: verify read-only channel pill, clickable Automation badge, and ParentLink with title.
	desktopApp := nsgotest.Start(t, root, nsgotest.Size(1120, 852), nsgotest.Environment(core.Environment{OS: core.OSMacOS, ReduceMotion: true}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	desktopApp.WaitFor(workspaceView, 30*time.Second)
	embeddedReady(desktopApp)
	embeddedRoute(desktopApp, "/b/default")
	embeddedRoute(desktopApp, "/b/default/s/10")
	desktopApp.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":"/b/default/s/10","title":"Telegram thread","main":false,"channel":"telegram"}`)
	desktopApp.WaitFor("id:chat-origin-pill >> text:telegram · read-only", 10*time.Second)

	desktopApp.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":"/b/default/s/10","title":"Daily check","main":false,"channel":"automation","automationId":"daily"}`)
	desktopApp.WaitFor("id:chat-automation-link >> text:Automation", 10*time.Second)
	desktopApp.AccessibilityAction("id:chat-automation-link", core.ActionActivate)
	desktopApp.WaitUntil(10*time.Second, func() bool {
		return webCommandCount(desktopApp, "dex-native-navigate", `"/b/default/automations/daily"`) > 0
	})
	embeddedRoute(desktopApp, "/b/default/automations/daily")

	embeddedRoute(desktopApp, "/b/default/s/20")
	desktopApp.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":"/b/default/s/20","title":"Child run","main":false,"channel":"web","parentId":5,"parentBotId":"default"}`)
	desktopApp.WaitFor("id:chat-parent-link >> text:…", 10*time.Second)
	desktopApp.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":"/b/default/s/20","title":"Child run","main":false,"channel":"web","parentId":5,"parentBotId":"default","parentTitle":"","parentMain":false}`)
	desktopApp.WaitFor("id:chat-parent-link >> text:a session", 10*time.Second)
	desktopApp.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":"/b/default/s/20","title":"Child run","main":false,"channel":"web","parentId":5,"parentBotId":"default","parentTitle":"Parent run","parentMain":false,"taskKey":"T-57","taskTitle":"ACL cleanup"}`)
	desktopApp.WaitFor("id:chat-parent-link >> text:Parent run", 10*time.Second)
	desktopApp.WaitFor("id:chat-task-badge >> text:T-57", 10*time.Second)
	desktopApp.AccessibilityAction("id:chat-task-badge", core.ActionActivate)
	desktopApp.WaitUntil(10*time.Second, func() bool {
		return webCommandCount(desktopApp, "dex-native-navigate", `"/board/T-57"`) > 0
	})
	embeddedRoute(desktopApp, "/board/T-57")
	embeddedRoute(desktopApp, "/b/default/s/20")
	desktopApp.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":"/b/default/s/20","title":"Child run","main":false,"channel":"web","parentId":5,"parentBotId":"default","parentTitle":"Parent run","parentMain":false}`)
	desktopApp.WaitFor("id:chat-parent-link >> text:Parent run", 10*time.Second)
	desktopApp.AccessibilityAction("id:chat-parent-link", core.ActionActivate)
	desktopApp.WaitUntil(10*time.Second, func() bool {
		return webCommandCount(desktopApp, "dex-native-navigate", `"/b/default/s/5"`) > 0
	})

	// Mobile: ParentLink hides text and keeps at least a 44pt touch target; task badge also keeps >= 44pt height.
	mobileApp := nsgotest.Start(t, root, nsgotest.Size(393, 852), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, ReduceMotion: true}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	readyNavigation(t, mobileApp)
	mobileApp.WaitFor("id:bot-default", 15*time.Second)
	mobileApp.Press("id:bot-default")
	expectNativeRoute(t, mobileApp, `{"action":"openSession","botId":"default"}`, "/b/default")
	mobileApp.WaitFor(workspaceView, 30*time.Second)
	embeddedReady(mobileApp)
	embeddedRoute(mobileApp, "/b/default")
	embeddedRoute(mobileApp, "/b/default/s/21")
	mobileApp.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":"/b/default/s/21","title":"Mobile child","main":false,"channel":"web","parentId":1,"parentBotId":"default","parentTitle":"Parent run","parentMain":true,"taskKey":"T-57","taskTitle":"ACL cleanup"}`)
	mobileApp.Press("id:bot-header-menu")
	mobileApp.WaitFor("id:chat-parent-link", 10*time.Second)
	mobileApp.WaitFor("id:chat-task-badge >> text:T-57", 10*time.Second)
	if mobileApp.Exists("id:chat-parent-link >> text:Parent run") {
		t.Fatal("mobile ParentLink should hide text label")
	}
	if got := mobileApp.FindMounted("id:chat-parent-link").Frame.Size; got.Width < 44 || got.Height < 44 {
		t.Fatalf("mobile ParentLink size = %+v, want at least 44x44", got)
	}
	if got := mobileApp.FindMounted("id:chat-task-badge").Frame.Size; got.Width < 44 || got.Height < 44 {
		t.Fatalf("mobile chat-task-badge size = %+v, want at least 44x44", got)
	}
	mobileApp.AccessibilityAction("id:chat-parent-link", core.ActionActivate)
	mobileApp.WaitForGone("id:sessions-sheet", time.Second)
	mobileApp.WaitUntil(10*time.Second, func() bool {
		return webCommandCount(mobileApp, "dex-native-navigate", `"/b/default"`) > 0
	})
}

func TestCommandItemsUseNavigationModel(t *testing.T) {
	t.Parallel()
	model := sampleNavigation(t)
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		shell := workspaceShell{navigation: core.NewSignal(cx, model), store: &workspaceStore{}, quickAsk: func() {}}
		got := map[string]string{}
		for _, item := range shell.commandItems(cx) {
			got[item.ID] = item.Label
		}
		for id, label := range map[string]string{"openSession:default:0": "Dex", "openSession:default:2": "Review · Dex", "sessions": "All sessions", "openAutomations:default:0": "Automations", "integrations": "Integrations"} {
			if got[id] != label {
				t.Errorf("%s = %s, want %s", id, got[id], label)
			}
		}
		if got["switch"] == "" || got["ask"] == "" {
			t.Errorf("missing host commands: %v", got)
		}
		return core.View{}
	})
}

func TestUserSwipesFromChatToBots(t *testing.T) {
	t.Parallel()
	// Given a phone on first launch.
	app := nsgotest.Start(t, root, nsgotest.Size(393, 852), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, ReduceMotion: true}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	app.WaitUntil(10*time.Second, func() bool { return len(app.QueryMounted("id:tab-bar")) == 1 })
	readyNavigation(t, app)
	app.WaitFor("id:bot-default", 10*time.Second)
	if app.Exists("role:button Toggle Sidebar") || app.Exists("id:mobile-back") {
		t.Fatal("unexpected root navigation")
	}
	if !app.Exists("id:bots-view >> text:Search") {
		t.Fatal("Bots list has no search field")
	}
	// Make the list scrollable even with only the default Bot.
	app.Resize(393, 110)
	app.Scroll("id:bots-view", 16)
	if app.Find("id:bots-view").Offset.Y == 0 {
		t.Fatal("list did not scroll")
	}
	app.SelectTab("id:tab-bar", 0)
	app.WaitUntil(time.Second, func() bool { return app.Find("id:bots-view").Offset.Y == 0 })
	app.Resize(393, 852)
	app.WaitFor("id:bot-default", 10*time.Second)
	// A long press must not also open the chat on release.
	hold := app.Touch("id:bot-default", core.Point{X: 60, Y: 22})
	hold.Hold(time.Second)
	hold.Lift()
	app.WaitFor("text:Automations", time.Second)
	app.Back()
	app.WaitForGone("text:Automations", time.Second)
	// When the user opens a Bot and swipes from the edge.
	app.Press("id:bot-default")
	expectNativeRoute(t, app, `{"action":"openSession","botId":"default"}`, "/b/default")
	app.WaitFor("id:mobile-back", time.Second)
	if !app.Exists("id:mobile-back >> text:Bots") {
		t.Fatal("Main chat has no Bots back label")
	}
	embeddedReady(app)
	embeddedRoute(app, "/b/default")
	embeddedRoute(app, "/b/default/s/42")
	if !app.Exists("id:mobile-back >> text:Bots") {
		t.Fatal("child session has no Bots back label")
	}
	const content = "id:mobile-content"
	edge := core.Point{X: 8, Y: 220}
	reset := func() {
		t.Helper()
		if x := app.Find(content).Style.Transform.TranslateX; x != 0 {
			t.Fatalf("offset after gesture = %v", x)
		}
	}
	finger := app.Touch(content, edge)
	finger.Move(core.Point{X: 65, Y: 220})
	if app.Find(content).Style.Transform.TranslateX != 57 {
		t.Fatal("content did not follow finger")
	}
	finger.Cancel()
	reset()
	app.DragAt(content, edge, core.Point{X: 12}, core.Point{X: 13}, core.Point{X: 14})
	reset()
	app.DragAt(content, edge, core.Point{X: 30}, core.Point{X: 170})
	app.WaitFor("id:bot-header-menu", time.Second)
	reset()
	if !app.Exists("id:mobile-back") {
		t.Fatal("first swipe skipped Main Chat")
	}
	app.DragAt(content, edge, core.Point{X: 30}, core.Point{X: 170})
	reset()
	// Then the list and tabs return.
	app.WaitUntil(10*time.Second, func() bool { return len(app.QueryMounted("id:tab-bar")) == 1 })
	app.WaitFor("id:bot-default", time.Second)
}

func TestUserRestoresMobileRouteUnlessOpeningALink(t *testing.T) {
	t.Parallel()
	// Given a saved Settings route from the local workspace.
	key := "dex-last-route:" + localWorkspaceTarget
	start := func() *nsgotest.App {
		return nsgotest.Start(t, root, nsgotest.Size(393, 852), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, ReduceMotion: true}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget, key: "/settings"}))
	}
	app := start()
	app.WaitFor("id:route-header >> text:Settings", 15*time.Second)
	embeddedReady(app)
	embeddedRoute(app, "/settings")
	sendNavigation(t, app, sampleNavigation(t))
	app.SelectTab("id:tab-bar", 2)
	embeddedRoute(app, "/integrations")
	if got, _ := app.Storage().GetItem(key); got != "/integrations" {
		t.Fatalf("saved route = %q", got)
	}
	// When a widget link arrives during startup, Board wins.
	app = start()
	app.OpenLinks(statusLink(localWorkspaceTarget, "/board"))
	app.WaitFor("id:route-header >> text:Board", 15*time.Second)
	app.WaitFor(workspaceView, 15*time.Second)
	id := app.FindMounted(workspaceView).ID
	embeddedReady(app)
	embeddedRoute(app, "/board")
	embeddedRoute(app, "/board/T-1")
	app.WaitFor("id:mobile-back", time.Second)
	if len(app.QueryMounted("id:tab-bar")) != 1 {
		t.Fatal("iPhone task detail lost the tab bar")
	}
	app.DragAt("id:mobile-content", core.Point{X: 12, Y: 230}, core.Point{X: 20}, core.Point{X: 130})
	sendNavigation(t, app, sampleNavigation(t))
	app.SelectTab("id:tab-bar", 0)
	app.Resize(640, 852)
	app.WaitFor("id:desktop-sidebar", time.Second)
	// Then navigation and tier changes keep the same document.
	if app.FindMounted(workspaceView).ID != id {
		t.Fatal("replaced canvas after widget launch")
	}
}

func TestUserDismissesLandscapeSheets(t *testing.T) {
	t.Parallel()
	// Given the Bots root in landscape.
	app := nsgotest.Start(t, root, nsgotest.Size(852, 393), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, ReduceMotion: true}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	readyNavigation(t, app)
	app.WaitFor("id:bot-default", 15*time.Second)
	// When each sheet opens, it covers the tabs.
	for _, sheet := range []struct{ button, panel string }{{"mobile-search", "id:command-search-dialog"}, {"create-bot", "role:dialog"}, {"", "id:workspace-switcher-dialog"}} {
		if sheet.button == "" {
			app.OpenLinks("dex-workspace://settings")
		} else {
			app.Press("id:" + sheet.button)
		}
		app.WaitFor(sheet.panel, time.Second)
		if len(app.QueryMounted("id:tab-bar")) != 0 {
			t.Fatal("tabs visible behind sheet")
		}
		// Then dragging it down returns to Bots.
		app.Pan(sheet.panel, core.Point{Y: 30}, core.Point{Y: 340})
		app.WaitForGone(sheet.panel, time.Second)
		app.Advance(time.Second / 60)
		app.SelectTab("id:tab-bar", 0)
	}
}

func TestUserReturnsToListSourceAfterChangingBotFilter(t *testing.T) {
	t.Parallel()
	app := nsgotest.Start(t, root, nsgotest.Size(393, 852), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, ReduceMotion: true}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	readyNavigation(t, app)
	app.WaitFor("id:bot-default", 10*time.Second)
	app.Press("id:bot-default")
	expectNativeRoute(t, app, `{"action":"openSession","botId":"default"}`, "/b/default")
	embeddedReady(app)
	embeddedRoute(app, "/b/default")
	app.Press("id:bot-header-menu")
	app.WaitFor("id:sessions-sheet", time.Second)
	app.Back()
	embeddedRoute(app, "/automations?bot=default")
	embeddedRoute(app, "/automations?bot=ops")
	before := webCommandCount(app, "dex-native-navigate", `"/b/default"`)
	app.Press("id:mobile-back")
	app.WaitUntil(time.Second, func() bool {
		return webCommandCount(app, "dex-native-navigate", `"/b/default"`) > before
	})
	embeddedRoute(app, "/b/default")
	app.Press("id:mobile-back")
	app.WaitFor("id:bot-default", time.Second)

	// A filter on the global list does not make the filtered Bot its parent.
	app.SelectTab("id:tab-bar", 1)
	embeddedRoute(app, "/board")
	embeddedRoute(app, "/board")
	embeddedRoute(app, "/artifacts")
	embeddedRoute(app, "/artifacts?bot=ops")
	app.WaitFor("id:route-header >> text:Artifacts", time.Second)
	app.Back()
	app.WaitFor("id:bot-default", time.Second)
}

func TestUserSeesNoSubtitleInMainChatOnTablet(t *testing.T) {
	t.Parallel()
	// Given two running Bots and a queued session for Dex.
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		store := &workspaceStore{attention: core.NewSignal(cx, &api.BoardAttention{Sessions: []api.BoardAttentionSession{
			{BotId: "default", Main: true, State: api.BoardAttentionSessionStateRunning},
			{BotId: "default", State: api.BoardAttentionSessionStateRunning},
			{BotId: "default", State: api.BoardAttentionSessionStateQueued},
			{BotId: "other", State: api.BoardAttentionSessionStateRunning},
		}})}
		shell := workspaceShell{store: store, navigation: core.NewSignal(cx, sampleNavigation(t))}
		return shell.chatHeading(cx, nativeRoute{kind: routeChat, botID: "default"}, false, func() string { return "Dex" })
	}, nsgotest.Size(834, 1210), nsgotest.Environment(core.Environment{OS: core.OSIOS}))
	// Then the heading is single-line: no "Main" label and no running count.
	if app.Exists("text:Main") || app.Exists("text:1 running") {
		t.Fatal("main heading must not carry a Main or running-count subtitle")
	}
	if !app.Exists("text:Dex") {
		t.Fatal("expected the Bot name as the only heading line")
	}
}

func TestUserOpensQuotaOnActiveCanvas(t *testing.T) {
	t.Parallel()
	// Given a Pad with a confirmed chat canvas.
	app := nsgotest.Start(t, root, nsgotest.Size(800, 1280), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomTablet, ReduceMotion: true}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	app.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(app)
	embeddedRoute(app, "/b/default")
	// When an old canvas sends a quota, the sidebar footer ignores it.
	send := func(route string) {
		app.Emit(workspaceView, "hostMessage", `{"op":"embeddedQuota","route":"`+route+`","quota":{"current":true,"label":"Codex 62%","name":"Codex","mode":"Used","windows":[{"label":"5h","value":62,"text":"62%"}]}}`)
	}
	send("/b/default/s/9")
	if app.Exists("id:sidebar-quota") {
		t.Fatal("stale quota")
	}
	send("/b/default")
	app.WaitFor("id:rail-quota", 10*time.Second)
	app.Press("id:rail-quota")
	// Then the same canvas opens the details, and the entry follows the layout.
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-quota-open", "true") })
	app.Resize(1280, 800)
	app.WaitFor("id:sidebar-quota", 10*time.Second)
	app.Resize(393, 852)
	app.Back()
	app.WaitUntil(10*time.Second, func() bool { return len(app.QueryMounted("id:tab-bar")) == 1 })
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-quota-visible", `"phone"`) })
}

func TestUserNavigatesFromIPhoneChatThroughSessions(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless iPhone shell")
	}
	// Given an iPhone with a notch and home indicator.
	env := core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, ReduceMotion: true, SafeArea: core.Edges{Top: 59, Bottom: 34}}
	app := nsgotest.Start(t, root, nsgotest.Size(393, 852), nsgotest.Environment(env), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	readyNavigation(t, app)
	app.WaitFor("id:bot-default", 15*time.Second)
	// Then the desktop sidebar drawer is not mounted on iPhone.
	if app.Exists("id:sidebar-drawer") || len(app.QueryMounted("id:sidebar-drawer")) != 0 {
		t.Fatal("iPhone mounts the desktop sidebar drawer")
	}
	// The Bots root header has one primary Create Bot action and no extra Artifacts icon.
	if app.Exists("id:bots-artifacts") {
		t.Fatal("Bots root still renders an extra Artifacts icon")
	}
	if frame := app.Find("id:create-bot").Frame.Size; frame.Width < 44 || frame.Height < 44 {
		t.Fatalf("Create Bot target = %+v, want at least 44x44", frame)
	}

	// When Main Chat opens, Back is labelled Bots and the centred title opens Sessions.
	app.Press("id:bot-default")
	expectNativeRoute(t, app, `{"action":"openSession","botId":"default"}`, "/b/default")
	app.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(app)
	embeddedRoute(app, "/b/default")
	app.WaitFor("id:bot-header-menu", 10*time.Second)
	if !app.Exists("id:mobile-back >> text:Bots") {
		t.Fatal("Main chat has no Bots back label")
	}
	if !app.Exists("id:bot-header-menu >> text:Dex") || !app.Exists("id:bot-header-menu >> text:Main chat") {
		t.Fatal("Main chat trigger is not the two-line Bot and Main chat control")
	}
	if app.Exists("id:open-drawer") {
		t.Fatal("iPhone chat header has a drawer toggle")
	}

	// When a long-named child session opens on iPhone.
	embeddedRoute(app, "/b/default/s/42")
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":"/b/default/s/42","title":"A very long workshop name that must truncate inside the iPhone header","main":false,"channel":"web","parentId":1,"parentBotId":"default","parentTitle":"Parent run","parentMain":true,"taskKey":"T-57","taskTitle":"ACL cleanup"}`)
	app.WaitFor("id:route-header >> text:A very long workshop name that must truncate inside the iPhone header", 10*time.Second)
	if !app.Exists("id:mobile-back >> text:Bots") {
		t.Fatal("child session has no Bots back label")
	}
	if !app.Exists("id:chat-parent-link") || !app.Exists("id:chat-task-badge") {
		t.Fatal("iPhone child header lost parent/task metadata")
	}
	// Trailing actions are a single More button with a 44pt target inside the window.
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedDesktop","route":"/b/default/s/42","available":true,"runnerName":"Netcup"}`)
	if app.Exists("id:new-isolated-session") || app.Exists("id:open-artifacts") || app.Exists("id:toggle-runner-desktop") {
		t.Fatal("iPhone Stitch header must keep chat actions behind More")
	}
	if frame := app.Find("id:chat-more").WindowFrame(); frame.Size.Width < 44 || frame.Size.Height < 44 || frame.Origin.X < 0 || frame.Origin.X+frame.Size.Width > 393 {
		t.Fatalf("More target = %+v, want at least 44x44 inside the iPhone window", frame)
	}
	if frame := app.Find("id:route-header").WindowFrame(); frame.Origin.Y < 59 {
		t.Fatalf("header top = %v, overlaps the top safe area 59", frame.Origin.Y)
	}
	// More contains the shipped chat actions, never unshipped placeholders.
	for _, item := range []struct{ id, want string }{
		{"id:bot-menu-new-session", `{"action":"newSession","botId":"default"}`},
		{"id:bot-menu-artifacts", `{"action":"openArtifacts","botId":"default"}`},
		{"id:bot-menu-settings", `{"action":"openBotSettings","botId":"default"}`},
	} {
		app.Press("id:chat-more")
		app.Press(item.id)
		if !webCommand(app, "dex-native-action", item.want) {
			t.Fatalf("missing %s action", item.id)
		}
	}
	app.Press("id:chat-more")
	app.Press("id:bot-menu-runner")
	app.WaitUntil(time.Second, func() bool { return webCommand(app, "dex-native-desktop-toggle", "true") })
	app.Press("id:chat-more")
	for _, fake := range []string{"Share session", "Rename session", "Archive session", "Delete session"} {
		if app.Exists("id:chat-more >> text:" + fake) {
			t.Fatalf("More shows unshipped action %q", fake)
		}
	}
	app.Back()

	// The centred title opens the Sessions sheet with its handle, search and filter chips.
	app.Press("id:bot-header-menu")
	app.WaitFor("id:sessions-sheet", 10*time.Second)
	app.Find("id:sessions-sheet-grabber")
	app.Find("id:sessions-sheet-title")
	app.Find("id:sheet-search")
	for _, chip := range []string{"all", "needs", "running"} {
		app.Find("id:sessions-filter-" + chip)
	}
	app.Back()
	app.WaitForGone("id:sessions-sheet", 10*time.Second)

	// Back returns to Main Chat.
	before := webCommandCount(app, "dex-native-navigate", `"/b/default"`)
	app.Press("id:mobile-back")
	app.WaitUntil(time.Second, func() bool { return webCommandCount(app, "dex-native-navigate", `"/b/default"`) > before })
	embeddedRoute(app, "/b/default")
	app.WaitFor("id:bot-header-menu", 10*time.Second)

	// At accessibility sizes the header title and More action still fit the window.
	env.FontScale = 2.3
	app.SetEnvironment(env)
	if frame := app.Find("id:chat-more").WindowFrame(); frame.Size.Width < 44 || frame.Size.Height < 44 || frame.Origin.X+frame.Size.Width > 393 {
		t.Fatalf("More action at large text size = %+v", frame)
	}
	if !app.Exists("id:route-header >> text:Dex") {
		t.Fatal("large text header lost the Bot title")
	}
	app.Press("id:mobile-back")
	app.WaitFor("id:bot-default", 10*time.Second)
}

func TestSidebarDrawerMountExcludesOnlyIPhone(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless shell environments")
	}
	// Given each platform/size combination that mounts the workspace shell,
	// the sidebar drawer mount decision renders from its environment.
	cases := []struct {
		name          string
		width, height core.Points
		env           core.Environment
		want          string
	}{
		{"iPhone", 393, 852, core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, ReduceMotion: true}, "false"},
		{"iPad", 834, 1210, core.Environment{OS: core.OSIOS, Idiom: core.IdiomTablet, ReduceMotion: true}, "true"},
		{"Android phone", 393, 852, core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, ReduceMotion: true}, "true"},
		{"Android tablet", 800, 1280, core.Environment{OS: core.OSAndroid, Idiom: core.IdiomTablet, ReduceMotion: true}, "true"},
		{"macOS narrow", 393, 852, core.Environment{OS: core.OSMacOS, Idiom: core.IdiomPhone, ReduceMotion: true}, "true"},
	}
	for _, tc := range cases {
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			return core.Text{TestID: "drawer-mounted", ContentFunc: func() string {
				if showSidebarDrawer(cx) {
					return "true"
				}
				return "false"
			}}
		}, nsgotest.Size(tc.width, tc.height), nsgotest.Environment(tc.env))
		app.WaitUntil(10*time.Second, func() bool {
			return app.Find("id:drawer-mounted").Text == tc.want
		})
		if got := app.Find("id:drawer-mounted").Text; got != tc.want {
			t.Fatalf("%s: drawer mount = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestUserOpensDrawerQuota(t *testing.T) {
	t.Parallel()
	// Given a narrow macOS window with an active CLI.
	app := nsgotest.Start(t, root, nsgotest.Size(393, 852), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomPhone, ReduceMotion: true}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	app.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(app)
	embeddedRoute(app, "/b/default")
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedQuota","route":"/b/default","quota":{"current":true,"label":"Codex 62%","name":"Codex","mode":"Used"}}`)
	// When the Owner opens the quota from the drawer.
	app.Focus("role:button Toggle Sidebar")
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	app.WaitFor("id:drawer-quota", 10*time.Second)
	app.Press("id:drawer-quota")
	// Then the sheet closes before the canvas displays the quota.
	app.WaitForGone("id:sidebar-drawer", 10*time.Second)
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-quota-open", "true") })
	app.Focus("id:open-artifacts")
	app.Emit(workspaceView, "hostMessage", `{"op":"quotaClosed"}`)
	app.WaitUntil(3*time.Second, func() bool { return app.Find("role:button Toggle Sidebar").Focused })
}

func TestUserNavigatesAppleSidebarAndReturnsToChat(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses headless window resizing")
	}
	for name, env := range map[string]core.Environment{
		"iPad": {OS: core.OSIOS, Idiom: core.IdiomTablet, ReduceMotion: true},
		"Mac":  {OS: core.OSMacOS, Idiom: core.IdiomDesktop, ReduceMotion: true},
	} {
		t.Run(name, func(t *testing.T) {
			// Given an expanded sidebar with the shared navigation model.
			app := nsgotest.Start(t, root, nsgotest.Size(1194, 834), nsgotest.Environment(env), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
			readyNavigation(t, app)
			canvas := app.FindMounted(workspaceView).ID
			for _, label := range []string{"Bots", "Board", "Integrations", "Settings"} {
				app.WaitFor("id:workspace-roots >> text:"+label, time.Second)
			}
			if app.Exists("id:tab-bar") || app.Exists("id:bot-header-menu") {
				t.Fatal("duplicate navigation in the split view")
			}
			app.Find("id:sidebar-main")
			app.Press("id:sidebar-sessions >> role:button Sessions")
			app.WaitForGone("id:sidebar-all-sessions", time.Second)
			app.Find("id:sidebar-bots >> text:Dex")
			app.Press("id:sidebar-sessions >> role:button Sessions")
			app.WaitFor("id:sidebar-all-sessions", time.Second)
			// When the user opens a child Session, then Bot settings from More.
			app.AccessibilityAction("id:session-default-2", core.ActionActivate)
			if !webCommand(app, "dex-native-action", `{"action":"openSession","botId":"default","sessionId":2}`) {
				t.Fatal("missing Session action")
			}
			embeddedRoute(app, "/b/default/s/2")
			app.Press("id:chat-more")
			app.Press("id:bot-menu-settings")
			if !webCommand(app, "dex-native-action", `{"action":"openBotSettings","botId":"default"}`) {
				t.Fatal("missing Bot settings action")
			}
			embeddedRoute(app, "/b/default/bot")
			app.Press("id:mobile-back")
			app.WaitUntil(time.Second, func() bool { return webCommand(app, "dex-native-navigate", `"/b/default/s/2"`) })
			embeddedRoute(app, "/b/default/s/2")
			app.Press("id:workspace-board")
			embeddedRoute(app, "/board")
			embeddedRoute(app, "/board/T-1")
			app.Press("id:mobile-back")
			embeddedRoute(app, "/board")
			before := webCommandCount(app, "dex-native-navigate", `"/b/default/s/2"`)
			app.Press("id:mobile-back")
			app.WaitUntil(time.Second, func() bool { return webCommandCount(app, "dex-native-navigate", `"/b/default/s/2"`) > before })
			embeddedRoute(app, "/b/default/s/2")
			// Then rotating or narrowing keeps the same Chat and WebView.
			app.Resize(834, 1194)
			if name == "iPad" {
				if got := app.FindMounted("id:sidebar-slot").Frame.Size.Width; got != 340 {
					t.Fatalf("iPad sidebar width = %v", got)
				}
				app.Press("id:toggle-split")
				app.WaitForGone("id:desktop-sidebar", time.Second)
				app.Resize(1194, 834)
				app.WaitFor("id:desktop-sidebar", time.Second)
				app.Resize(834, 1194)
				app.WaitForGone("id:desktop-sidebar", time.Second)
				app.Press("id:toggle-split")
				app.WaitFor("id:desktop-sidebar", time.Second)
			} else {
				app.WaitFor("id:rail-bots", time.Second)
				app.Find("id:rail-settings")
				if top := app.Find("id:rail-bots").Frame.Origin.Y; top < macTitleBarHeight {
					t.Fatalf("Bots overlaps the title bar at y=%v", top)
				}
				app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
				app.WaitFor("id:drawer-sidebar >> id:sidebar-main", time.Second)
				app.Back()
				app.WaitForGone("id:sidebar-drawer", time.Second)
				app.Resize(560, 800)
				app.WaitForGone("id:pad-rail", time.Second)
				app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
				app.WaitFor("id:drawer-sidebar >> id:sidebar-main", time.Second)
				app.Back()
				app.WaitForGone("id:sidebar-drawer", time.Second)
			}
			if app.FindMounted(workspaceView).ID != canvas || app.Exists("id:tab-bar") {
				t.Fatal("lost canvas or repeated tabs")
			}
		})
	}
}

func TestUserNavigatesAppleSidebarWithArrowKeys(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses headless keyboard input")
	}
	for name, env := range map[string]core.Environment{
		"iPad": {OS: core.OSIOS, Idiom: core.IdiomTablet, ReduceMotion: true},
		"Mac":  {OS: core.OSMacOS, Idiom: core.IdiomDesktop, ReduceMotion: true},
	} {
		t.Run(name, func(t *testing.T) {
			// Given a Bot and its Main Chat shortcut in the same sidebar.
			app := nsgotest.Start(t, root, nsgotest.Size(1194, 834), nsgotest.Environment(env), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
			readyNavigation(t, app)
			const bot = "id:sidebar-bots >> label:Dex"
			const main = `{"action":"openSession","botId":"default"}`
			const review = `{"action":"openSession","botId":"default","sessionId":2}`
			app.Press(bot)
			app.Key("down")
			if app.Find(bot).Props.Selected || !app.Find("id:sidebar-main").Props.Selected {
				t.Error("Down should select only Main Chat")
			}
			app.Key("down")
			if !webCommand(app, "dex-native-action", review) {
				t.Error("Down did not reach Review from Dex")
			}

			// When the user leaves Chat, returns to Dex and opens Settings.
			model := sampleNavigation(t)
			visit := func(row, path, botID string, sessionID int64) {
				app.Press(row)
				embeddedRoute(app, path)
				model.CurrentBotID, model.CurrentSessionID = botID, sessionID
				sendNavigation(t, app, model)
			}
			visit("id:workspace-board", "/board", "", 0)
			visit(bot, "/b/default", "default", 1)
			app.WaitFor("id:sidebar-main", time.Second)
			visit("id:workspace-settings", "/settings/general", "", 0)
			app.WaitForGone("id:sidebar-main", time.Second)
			app.WaitUntil(time.Second, func() bool { return app.Find("id:workspace-settings").Props.Selected })

			// Then Down from Settings still opens Dex.
			before := webCommandCount(app, "dex-native-action", main)
			app.Key("down")
			if webCommandCount(app, "dex-native-action", main) != before+1 {
				t.Fatal("Down did not open Dex from Settings")
			}

			// A Main row with status replaces the shortcut and keeps its action.
			embeddedRoute(app, "/b/default")
			model.CurrentBotID, model.CurrentSessionID = "default", 1
			group := &model.SessionGroups[0]
			group.Sessions = append([]navigationSession{{ID: 1, BotID: "default", Kind: "Main", Title: "Main Chat", State: "attention"}}, group.Sessions...)
			sendNavigation(t, app, model)
			app.WaitFor("id:session-default-1", time.Second)
			app.Key("down")
			if app.Exists("id:sidebar-main") || !app.Find("id:session-default-1").Props.Selected || webCommandCount(app, "dex-native-action", main) != before+2 {
				t.Fatal("Down did not select the active Main row")
			}
			app.Key("up")
			if !app.Find(bot).Props.Selected {
				t.Fatal("Up did not return to Dex")
			}
		})
	}
}

func TestSessionsSheetShowsHandleHeaderSearchAndFilters(t *testing.T) {
	t.Parallel()
	env := core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, ReduceMotion: true}
	app := nsgotest.Start(t, root, nsgotest.Size(393, 852), nsgotest.Environment(env), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	readyNavigation(t, app)
	app.WaitFor("id:bot-default", 15*time.Second)
	app.Press("id:bot-default")
	expectNativeRoute(t, app, `{"action":"openSession","botId":"default"}`, "/b/default")
	app.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(app)
	embeddedRoute(app, "/b/default")
	app.WaitFor("id:bot-header-menu", 10*time.Second)

	open := func() {
		t.Helper()
		app.Press("id:bot-header-menu")
		app.WaitFor("id:sessions-sheet", 10*time.Second)
	}
	closeSheet := func() {
		t.Helper()
		app.Back()
		app.WaitForGone("id:sessions-sheet", 10*time.Second)
	}

	open()
	app.Find("id:sessions-sheet-grabber")
	app.Find("id:sessions-sheet-title")
	if frame := app.Find("id:new-isolated-session").Frame.Size; frame.Height < 48 {
		t.Fatalf("New session target height = %v, want at least 48", frame.Height)
	}
	app.Find("id:sheet-search")
	for _, chip := range []string{"all", "needs", "running"} {
		if frame := app.Find("id:sessions-filter-" + chip).Frame.Size; frame.Height < 48 {
			t.Fatalf("%s chip height = %v, want at least 48", chip, frame.Height)
		}
	}
	// The Needs you filter keeps the attention row; Running hides it.
	app.Press("id:sessions-filter-needs")
	app.WaitFor("id:sheet-sessions >> text:Review", time.Second)
	app.Press("id:sessions-filter-running")
	app.WaitForGone("id:sheet-sessions >> text:Review", time.Second)
	app.Press("id:sessions-filter-all")
	app.WaitFor("id:sheet-sessions >> text:Review", time.Second)
	closeSheet()

	// Search filters sessions case-insensitively.
	open()
	app.Type("id:sheet-search", "review")
	app.WaitFor("id:sheet-sessions >> text:Review", time.Second)
	if app.Exists("id:sheet-sessions >> text:Main Chat") {
		t.Fatal("search left the non-matching Main row visible")
	}
	app.Press("id:sheet-sessions >> text:Review")
	if !webCommand(app, "dex-native-action", `{"action":"openSession","botId":"default","sessionId":2}`) {
		t.Fatal("sheet selection did not open the session")
	}
	app.WaitForGone("id:sessions-sheet", time.Second)
}

func TestAndroidPhoneChatHeaderUses48TargetsAndNoDivider(t *testing.T) {
	t.Parallel()
	env := core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, ReduceMotion: true}
	app := nsgotest.Start(t, root, nsgotest.Size(393, 852), nsgotest.Environment(env), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	readyNavigation(t, app)
	app.WaitFor("id:bot-default", 15*time.Second)
	app.Press("id:bot-default")
	expectNativeRoute(t, app, `{"action":"openSession","botId":"default"}`, "/b/default")
	app.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(app)
	embeddedRoute(app, "/b/default")
	embeddedRoute(app, "/b/default/s/2")
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":"/b/default/s/2","title":"Review","main":false}`)
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedDesktop","route":"/b/default/s/2","available":true,"runnerName":"Netcup"}`)
	app.WaitFor("id:toggle-runner-desktop", 10*time.Second)
	for _, id := range []string{"mobile-back", "open-artifacts", "toggle-runner-desktop", "chat-more"} {
		if frame := app.Find("id:" + id).WindowFrame(); frame.Size.Width < 48 || frame.Size.Height < 48 {
			t.Fatalf("%s target = %+v, want at least 48x48", id, frame)
		}
	}
	actions := app.Find("id:chat-actions")
	if len(actions.Children) != 3 {
		t.Fatalf("Android Phone chat header has %d actions, want Artifacts, Runner, and More with no divider", len(actions.Children))
	}
	for i, child := range actions.Children {
		if child.Frame.Size.Width < 48 || child.Frame.Size.Height < 48 {
			t.Fatalf("chat action %d frame = %+v, want at least 48x48", i, child.Frame)
		}
	}
	// More is the vertical-ellipsis menu with New session and Bot settings.
	app.Press("id:chat-more")
	app.Press("id:bot-menu-settings")
	if !webCommand(app, "dex-native-action", `{"action":"openBotSettings","botId":"default"}`) {
		t.Fatal("missing Bot settings action")
	}
	app.Press("id:chat-more")
	app.Press("id:bot-menu-new-session")
	if !webCommand(app, "dex-native-action", `{"action":"newSession","botId":"default"}`) {
		t.Fatal("missing new session action")
	}
}

func TestIPadSidebarToggleAndSettingsSubnav(t *testing.T) {
	t.Parallel()
	env := core.Environment{OS: core.OSIOS, Idiom: core.IdiomTablet, ReduceMotion: true}
	storage := map[string]string{savedOriginKey: localWorkspaceTarget}
	app := nsgotest.Start(t, root, nsgotest.Size(1194, 834), nsgotest.Environment(env), nsgotest.Storage(storage))
	readyNavigation(t, app)
	canvas := app.FindMounted(workspaceView).ID
	app.WaitFor("id:desktop-sidebar", 10*time.Second)
	if got := app.FindMounted("id:sidebar-slot").Frame.Size.Width; got != 340 {
		t.Fatalf("iPad sidebar width = %v, want 340", got)
	}
	// Landscape opens by default and toggles without replacing the canvas.
	app.Press("id:toggle-split")
	app.WaitForGone("id:desktop-sidebar", time.Second)
	if app.Exists("id:pad-rail") {
		t.Fatal("iPad collapsed sidebar showed a rail")
	}
	app.Press("id:toggle-split")
	app.WaitFor("id:desktop-sidebar", time.Second)

	// Portrait remembers the toggle state in storage.
	app.Resize(834, 1194)
	app.WaitFor("id:desktop-sidebar", time.Second)
	if got := app.FindMounted("id:sidebar-slot").Frame.Size.Width; got != 340 {
		t.Fatalf("iPad portrait sidebar width = %v, want 340", got)
	}
	app.Press("id:toggle-split")
	app.WaitForGone("id:desktop-sidebar", time.Second)
	if saved, _ := app.Storage().GetItem(sidebarOpenKey); saved != "false" {
		t.Fatalf("saved iPad sidebar state = %q, want false", saved)
	}
	// Landscape opens again, and returning to portrait restores the saved collapse.
	app.Resize(1194, 834)
	app.WaitFor("id:desktop-sidebar", time.Second)
	app.Resize(834, 1194)
	app.WaitForGone("id:desktop-sidebar", time.Second)
	app.Press("id:toggle-split")
	app.WaitFor("id:desktop-sidebar", time.Second)
	if app.FindMounted(workspaceView).ID != canvas {
		t.Fatal("toggling the iPad sidebar replaced the warm canvas")
	}

	// Settings routes show inline sub-navigation in the iPad sidebar.
	embeddedRoute(app, "/settings/general")
	app.WaitFor("id:sidebar-settings-sections", 10*time.Second)
	for _, page := range []string{"general", "providers", "runners", "about"} {
		app.Find("id:settings-" + page)
	}
	if !app.Find("id:settings-general").Props.Selected {
		t.Fatal("General is not selected for /settings/general")
	}
	app.Press("id:settings-providers")
	app.WaitUntil(10*time.Second, func() bool {
		return webCommandCount(app, "dex-native-navigate", `"/settings/providers"`) > 0
	})
}

func TestMacCollapsedRailAndNarrowDrawer(t *testing.T) {
	t.Parallel()
	app := startMacDesktop(t, root, nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}), nsgotest.Size(1120, 760))
	readyNavigation(t, app)
	canvas := app.FindMounted(workspaceView).ID
	app.WaitFor("id:desktop-sidebar", 10*time.Second)
	if app.Exists("id:pad-rail") {
		t.Fatal("open Mac sidebar showed a rail")
	}
	// Collapsing the Mac desktop sidebar shows the 64pt icon rail.
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	app.WaitFor("id:pad-rail", 10*time.Second)
	if frame := app.Find("id:pad-rail").Frame; frame.Size.Width != 64 {
		t.Fatalf("Mac rail width = %v, want 64", frame.Size.Width)
	}
	app.Find("id:open-drawer")
	app.Find("id:rail-bots")
	app.Find("id:rail-board")
	app.Find("id:rail-integrations")
	app.Find("id:rail-settings")
	app.Find("id:rail-search")
	if app.FindMounted(workspaceView).ID != canvas {
		t.Fatal("collapsing the Mac sidebar replaced the warm canvas")
	}
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	app.WaitForGone("id:pad-rail", 10*time.Second)

	// The narrow Mac drawer keeps the 288pt width.
	app.Resize(393, 852)
	app.WaitForGone("id:pad-rail", 10*time.Second)
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	app.WaitFor("id:sidebar-drawer", 10*time.Second)
	if frame := app.Find("id:sidebar-drawer").WindowFrame(); frame.Size.Width != 288 {
		t.Fatalf("Mac narrow drawer width = %v, want 288", frame.Size.Width)
	}
}

func TestAndroidTabletRailIs84LabelledAndCollapsesFromDrawer(t *testing.T) {
	t.Parallel()
	env := core.Environment{OS: core.OSAndroid, Idiom: core.IdiomTablet, ReduceMotion: true}
	app := nsgotest.Start(t, root, nsgotest.Size(800, 1280), nsgotest.Environment(env), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	readyNavigation(t, app)
	rail := app.WaitFor("id:pad-rail", 10*time.Second)
	if rail.Frame.Size.Width != 84 {
		t.Fatalf("Android tablet rail width = %v, want 84", rail.Frame.Size.Width)
	}
	for _, id := range []string{"rail-bots", "rail-board", "rail-integrations", "rail-settings", "rail-sessions"} {
		button := app.Find("id:" + id)
		if button.Frame.Size.Height < 48 || button.Frame.Size.Width < 48 {
			t.Fatalf("%s target = %+v, want at least 48x48", id, button.Frame.Size)
		}
	}
	for label, id := range map[string]string{"Bots": "rail-bots", "Board": "rail-board", "Integrations": "rail-integrations", "Settings": "rail-settings"} {
		app.Find("id:" + id + " >> text:" + label)
	}
	// The badge sits inside its destination without clipping.
	badge := app.Find("id:rail-board >> id:rail-board-badge").WindowFrame()
	dest := app.Find("id:rail-board").WindowFrame()
	if badge.Origin.X < dest.Origin.X || badge.Origin.Y < dest.Origin.Y || badge.Origin.X+badge.Size.Width > dest.Origin.X+dest.Size.Width || badge.Origin.Y+badge.Size.Height > dest.Origin.Y+dest.Size.Height {
		t.Fatalf("rail badge %+v clips outside %+v", badge, dest)
	}

	// At 1280px the drawer can collapse to the same 84pt rail and expand again.
	app.Resize(1280, 800)
	app.WaitForGone("id:pad-rail", 10*time.Second)
	app.WaitFor("id:desktop-sidebar", 10*time.Second)
	app.Press("id:collapse-drawer")
	app.WaitFor("id:pad-rail", 10*time.Second)
	if frame := app.Find("id:pad-rail").Frame; frame.Size.Width != 84 {
		t.Fatalf("collapsed Android drawer rail width = %v, want 84", frame.Size.Width)
	}
	app.Find("id:rail-sessions")
	app.Press("id:open-drawer")
	app.WaitForGone("id:pad-rail", 10*time.Second)
	app.WaitFor("id:workspace-bots", 10*time.Second)
}

func TestArtifactsPopoverRowsReachTargetHeight(t *testing.T) {
	t.Parallel()
	env := core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, ReduceMotion: true}
	app := nsgotest.Start(t, root, nsgotest.Size(393, 852), nsgotest.Environment(env), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	readyNavigation(t, app)
	app.WaitFor("id:bot-default", 15*time.Second)
	app.Press("id:bot-default")
	expectNativeRoute(t, app, `{"action":"openSession","botId":"default"}`, "/b/default")
	app.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(app)
	embeddedRoute(app, "/b/default")
	sendNavigation(t, app, sampleNavigation(t))
	app.WaitFor("id:open-artifacts", 10*time.Second)
	app.AccessibilityAction("id:open-artifacts", core.ActionActivate)
	app.WaitFor("id:artifacts-popover >> text:Notes", 10*time.Second)
	for _, selector := range []string{"id:artifacts-popover >> role:button Notes", "id:artifacts-popover >> role:button Report", "id:all-artifacts"} {
		view := app.Find(selector)
		if view.Frame.Size.Height < 48 {
			t.Fatalf("%s height = %v, want at least the 48dp target", selector, view.Frame.Size.Height)
		}
	}
}

func TestBotsLoadingSkeletonWhileNavigationLoads(t *testing.T) {
	t.Parallel()
	for name, os := range map[string]core.OS{"iOS": core.OSIOS, "Android": core.OSAndroid} {
		t.Run(name, func(t *testing.T) {
			env := core.Environment{OS: os, Idiom: core.IdiomPhone, ReduceMotion: true}
			app := nsgotest.Start(t, root, nsgotest.Size(393, 852), nsgotest.Environment(env), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
			app.WaitFor("id:navigation-loading", 15*time.Second)
			app.Find("id:bots-skeleton")
			app.Find("id:bots-skeleton-search")
			if rows := len(app.QueryMounted("id:bots-skeleton-row")); rows != 4 {
				t.Fatalf("loading skeleton rows = %d, want 4", rows)
			}
			readyNavigation(t, app)
			app.WaitForGone("id:navigation-loading", 10*time.Second)
			app.WaitFor("id:bots-view", 10*time.Second)
		})
	}
}

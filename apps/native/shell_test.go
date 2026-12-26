//go:build !js

package main

import (
	"encoding/json/v2"
	"strconv"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/vaayne/dex/apps/native/internal/webview"
)

const workspaceView = "id:dex-workspace"

func thinReady(app *nsgotest.App) {
	app.Emit(workspaceView, "hostMessage", `{"op":"ready","embedded":false}`)
}

func surfaceReady(app *nsgotest.App) {
	app.Emit(workspaceView, "hostMessage", `{"op":"ready","embedded":true}`)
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

func TestUserReturnsFromWebSubpagesWithoutTakingBackAtRoot(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("This test supplies Back and bridge events to the headless Android host.")
	}
	app := nsgotest.Start(t, root, nsgotest.Size(390, 844),
		nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}),
		nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	app.WaitFor("id:mobile-bots-page", 15*time.Second)
	// Open a Web Surface tab root (/board) so the single keep-alive WebView is visible at a tab root.
	app.OpenLinks(statusLink(localWorkspaceTarget, "/board"))
	canvas := app.WaitFor(workspaceView, 15*time.Second)
	var config webview.Config
	if raw, ok := canvas.NativeProps["config"].(string); !ok || json.Unmarshal([]byte(raw), &config) != nil || config.InitialPath != nativeSurfaceInitialPath {
		t.Fatalf("WebView config = %+v, want unified surface path %q", canvas.NativeProps, nativeSurfaceInitialPath)
	}

	// Given a non-embedded legacy handshake, the unified surface host ignores its Back report.
	app.Emit(workspaceView, "hostMessage", `{"op":"ready","embedded":false}`)
	app.Emit(workspaceView, "hostMessage", `{"op":"canGoBack","canGoBack":true}`)
	app.Back()
	if app.BackUnhandled != 1 || webCommand(app, "dex-native-oauth", "true") {
		t.Fatal("the mismatched handshake took Back or enabled OAuth")
	}

	// When the unified Web Surface connects, only a Web overlay/subpage that can go back takes Back.
	surfaceReady(app)
	if !webCommand(app, "dex-native-oauth", "true") {
		t.Fatal("the unified surface did not enable OAuth")
	}
	app.Emit(workspaceView, "hostMessage", `{"op":"canGoBack","canGoBack":true}`)
	app.OpenLinks(webview.SettingsURL)
	app.WaitFor("id:workspace-switcher-dialog", 10*time.Second)
	app.Back()
	app.WaitForGone("id:workspace-switcher-dialog", 10*time.Second)
	if webCommand(app, "dex-native-back", "true") {
		t.Fatal("Back reached Web through the native workspace switcher")
	}
	app.Back()
	if app.BackUnhandled != 1 || webCommandCount(app, "dex-native-back", "true") != 1 {
		t.Fatal("Back did not reach the subpage")
	}
	app.Emit(workspaceView, "hostMessage", `{"op":"canGoBack","canGoBack":false}`)
	app.Back()
	if app.BackUnhandled != 2 || webCommandCount(app, "dex-native-back", "true") != 1 {
		t.Fatal("Back at the Web root did not return to Android")
	}

	// Then an unloaded page loses its Back claim without replacing the view.
	app.Emit(workspaceView, "hostMessage", `{"op":"canGoBack","canGoBack":true}`)
	app.Emit(workspaceView, "hostMessage", `{"op":"unready"}`)
	app.Back()
	if app.BackUnhandled != 3 || app.FindMounted(workspaceView).ID != canvas.ID {
		t.Fatal("unready kept the Back claim or replaced the WebView")
	}
}

func TestUserOpensSharesAndSystemLinksInTheReadyWebWorkspace(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("This test supplies share and link events to the headless iOS host.")
	}
	app := nsgotest.Start(t, root, nsgotest.Size(393, 852),
		nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone}),
		nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	app.WaitFor("id:mobile-bots-page", 15*time.Second)
	app.OpenLinks(statusLink(localWorkspaceTarget, "/board"))
	app.WaitFor(workspaceView, 15*time.Second)
	app.ReceiveShare(core.SharedItem{Text: "Shared notes"})
	const share = `{"text":"Shared notes"}`
	if webCommand(app, "dex-native-share", share) {
		t.Fatal("the host sent a share before readiness")
	}
	surfaceReady(app)
	app.WaitUntil(10*time.Second, func() bool {
		return webCommand(app, "dex-native-share", share)
	})
	// Opening a Board system link routes /board into the keep-alive Web Surface.
	app.Emit(workspaceView, "hostMessage", `{"op":"notify","kind":"notice","botId":"default","sessionSeg":"23","itemId":"item","title":"Dex"}`)
	app.OpenLinks(statusLink(localWorkspaceTarget, "/board"))
	app.WaitUntil(10*time.Second, func() bool {
		return webCommand(app, "dex-native-navigate", `"/board"`)
	})

	// Pressing a session notification switches back to Chat and delivers the session route.
	app.PressNotification(formatNotificationID(localWorkspaceTarget, "notice", "default", "23", "item"))
	app.WaitFor(workspaceView, 10*time.Second)
	app.WaitUntil(10*time.Second, func() bool {
		return webCommand(app, "dex-native-navigate", `"/b/default/s/23"`)
	})
	app.Emit(workspaceView, "hostMessage", `{"op":"notify","kind":"notice","botId":"default","sessionSeg":"24","itemId":"item","title":"Dex"}`)
	app.Emit(workspaceView, "hostMessage", `{"op":"unready"}`)
	app.PressNotification(formatNotificationID(localWorkspaceTarget, "notice", "default", "24", "item"))
	if webCommand(app, "dex-native-navigate", `"/b/default/s/24"`) {
		t.Fatal("the notification opened before readiness")
	}
	surfaceReady(app)
	app.WaitUntil(10*time.Second, func() bool {
		return webCommand(app, "dex-native-navigate", `"/b/default/s/24"`)
	})

	// Return to the /board Web Surface tab root before checking root-vs-subpage edge swipe.
	app.OpenLinks(statusLink(localWorkspaceTarget, "/board"))
	app.WaitFor(workspaceView, 10*time.Second)
	const content = "id:mobile-content"
	edge := core.Point{X: 8, Y: 220}
	swipe := func() { app.DragAt(content, edge, core.Point{X: 30}, core.Point{X: 170}) }
	swipe()
	if webCommand(app, "dex-native-back", "true") {
		t.Fatal("a swipe at the root reached Web")
	}
	app.Emit(workspaceView, "hostMessage", `{"op":"canGoBack","canGoBack":true}`)
	finger := app.Touch(content, edge)
	finger.Move(core.Point{X: 65, Y: 220})
	if app.Find(content).Style.Transform.TranslateX != 0 {
		t.Fatal("the edge gesture moved the workspace")
	}
	finger.Cancel()
	swipe()
	if webCommandCount(app, "dex-native-back", "true") != 1 {
		t.Fatal("the edge swipe did not go back once")
	}
}

func TestUserGetsMacCommandsAndAppearanceInTheSameWorkspace(t *testing.T) {
	t.Parallel()
	app := startMacRemoteWorkspace(t, nil)
	id := app.FindMounted(workspaceView).ID
	thinReady(app)
	for _, cmd := range []struct{ menu, label, name string }{
		{"Dex", "Settings…", "settings"},
		{"File", "New Session", "new-session"},
		{"File", "Open Board", "board"},
		{"View", "Search…", "search"},
		{"View", "Sessions…", "switcher"},
		{"View", "Toggle Sidebar", "toggle-sidebar"},
		{"View", "Toggle Sessions", "toggle-session-rail"},
	} {
		app.ChooseMenu(cmd.menu, cmd.label)
		if !webCommand(app, "dex-native-command", strconv.Quote(cmd.name)) {
			t.Errorf("menu did not send %s", cmd.name)
		}
	}
	app.Back()
	if webCommandCount(app, "dex-native-back", "true") != 1 {
		t.Fatalf("macOS Back did not reach the ready WebView: count=%d", webCommandCount(app, "dex-native-back", "true"))
	}
	for _, mode := range []string{"dark", "light"} {
		value := strconv.Quote(mode)
		app.Emit(workspaceView, "hostMessage", `{"op":"appearance","value":`+value+`}`)
		view := app.FindMounted(workspaceView)
		if !webCommand(app, "dex-native-appearance", value) || view.NativeProps["dark"] != (mode == "dark") || view.ID != id {
			t.Fatalf("appearance %s did not reach the current workspace: %+v", mode, view.NativeProps)
		}
	}
}

func TestUserGetsMacDragAreasOnlyWithATitleBar(t *testing.T) {
	t.Parallel()
	env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, TitleBar: core.Edges{Top: 52, Left: 80}}
	var geometry hostCapabilitiesPayload
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		host := workspaceHost{}
		client := &workspaceClient{origin: localWorkspaceTarget}
		shell := workspaceShell{host: &host, client: client, appearance: core.NewSignal(cx, core.AppearanceSystem),
			webCanGoBack: core.NewSignal(cx, false), artifactViewer: newArtifactViewer(cx)}
		cx.Effect(func() { geometry = workspaceGeometry(cx, true, false) })
		return shell.workspace(cx)
	}, nsgotest.Environment(env), nsgotest.Size(800, 640))
	if top, leading := app.Find("id:mac-titlebar-drag-top").Bounds(), app.Find("id:mac-titlebar-drag-leading").Bounds(); top.Size.Height != 8 || top.Size.Width != 800 || leading.Size.Width != 52 || leading.Size.Height != 52 {
		t.Fatalf("drag areas: top %+v, leading %+v", top, leading)
	}
	if geometry.TitlebarHeight == nil || *geometry.TitlebarHeight != 52 || geometry.TrafficLightWidth == nil || *geometry.TrafficLightWidth != 80 {
		t.Fatalf("missing title bar geometry: %+v", geometry)
	}
	for _, next := range []core.Environment{
		{OS: core.OSMacOS, Idiom: core.IdiomDesktop, FullScreen: true},
		{OS: core.OSAndroid, Idiom: core.IdiomTablet, TitleBar: env.TitleBar},
	} {
		app.SetEnvironment(next)
		if app.Exists("id:mac-titlebar-drag-top") || app.Exists("id:mac-titlebar-drag-leading") {
			t.Fatalf("unexpected drag area on %+v", next)
		}
		if geometry.TitlebarHeight != nil || geometry.TrafficLightWidth != nil {
			t.Fatalf("unexpected title bar geometry: %+v", geometry)
		}
	}
}

func TestUserReportsAndroidBackOwnershipWithoutPressingBack(t *testing.T) {
	t.Parallel()
	cx := core.NewRoot(core.RootOptions{})
	t.Cleanup(cx.Dispose)
	tree := core.NewTree(cx, nil)
	tree.SetEnvironment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone})
	tree.Resize(core.Size{Width: 390, Height: 844}, core.Geometry{})
	host := workspaceHost{}
	tree.Mount(func(cx *core.Scope) core.Node {
		back := core.NewSignal(cx, false)
		cx.OnBackPressWith(back.Get, core.BackOptions{Takes: back.Get})
		shell := workspaceShell{host: &host, client: &workspaceClient{origin: localWorkspaceTarget},
			appearance: core.NewSignal(cx, core.AppearanceSystem), webCanGoBack: back, artifactViewer: newArtifactViewer(cx)}
		return mobileWorkspaceContent(cx, nil, shell.thinWebView(cx), back.Get)
	})
	var history []bool
	commit := func() {
		if batch := tree.Commit(); batch != nil {
			for _, item := range batch.Items {
				if item.Kind.String() == "ItemHistory" {
					history = append(history, item.BackTaken)
				}
			}
		}
	}
	commit()
	host.pane.OnMessage(`{"op":"ready","embedded":false}`)
	commit()
	if len(history) > 0 && history[len(history)-1] {
		t.Fatalf("new workspace took Back: %v", history)
	}
	for _, take := range []bool{true, false} {
		history = nil
		host.pane.OnMessage(`{"op":"canGoBack","canGoBack":` + strconv.FormatBool(take) + `}`)
		commit()
		if len(history) != 1 || history[0] != take {
			t.Fatalf("canGoBack=%t produced history %v", take, history)
		}
	}
}

func TestUserCanSwitchFromAnIncompatibleRemoteWorkspace(t *testing.T) {
	t.Parallel()
	for _, event := range []string{"legacy handshake", "timeout"} {
		t.Run(event, func(t *testing.T) {
			app := startMacRemoteWorkspace(t, nil)
			const card = "id:incompatible-server"
			if event == "legacy handshake" {
				app.Emit(workspaceView, "hostMessage", `{"op":"ready","embedded":true}`)
			} else {
				app.Emit(workspaceView, "finished", nil)
				app.Advance(time.Second)
				if app.Exists(card) {
					t.Fatal("the warning appeared before the timeout")
				}
				app.Advance(time.Second)
			}
			app.Find(card)
			app.Press(card + " >> role:button Switch Workspace")
			app.Find("id:workspace-switcher-dialog")
			app.Key("escape")
			app.WaitForGone("id:workspace-switcher-dialog", time.Second)
			thinReady(app)
			app.WaitForGone(card, time.Second)
			app.Emit(workspaceView, "hostReset", nil)
			app.Emit(workspaceView, "finished", nil)
			thinReady(app)
			app.Advance(2 * time.Second)
			if app.Exists(card) {
				t.Fatal("a completed handshake left the warning timer active")
			}
		})
	}
}

package main

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"
)

func startMacDesktop(t *testing.T, view func(*core.Scope) core.Node, opts ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	if nsgotest.Target() != "" {
		t.Skip("This test uses the headless menu bar and window model.")
	}
	return nsgotest.Start(t, view, append(opts, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))...)
}

func TestUserClosesAndRestoresMacWorkspace(t *testing.T) {
	t.Setenv("DEX_DATA_DIR", t.TempDir())
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		if err := cx.Storage().SetItem(savedOriginKey, localWorkspaceTarget); err != nil {
			t.Fatal(err)
		}
		return root(cx)
	})
	workspace := app.WaitFor("id:dex-workspace", 15*time.Second).ID
	assertMacTitleBar(t, app, core.TitleBarHidden, 48)

	if app.CloseWindow() {
		t.Fatal("closing the main window destroyed it instead of hiding it")
	}
	if len(app.Window) == 0 || app.Window[len(app.Window)-1].Action != nsgotest.WindowHide {
		t.Fatal("closing the main window did not hide it")
	}
	if app.Quits != 0 {
		t.Fatal("closing the main window quit Dex")
	}

	app.ClickTrayTitle("Dex", core.MouseButtonLeft)
	if app.Window[len(app.Window)-1].Action != nsgotest.WindowOrderFront {
		t.Fatal("clicking Dex in the menu bar did not restore the main window")
	}
	if got := app.Find("id:dex-workspace").ID; got != workspace {
		t.Fatal("restoring the main window replaced the active workspace")
	}
}

func startMacRemoteWorkspace(t *testing.T, onQuitRequest func(*core.QuitRequest)) *nsgotest.App {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		if err := cx.Storage().SetItem(savedOriginKey, server.URL); err != nil {
			t.Fatal(err)
		}
		if onQuitRequest != nil {
			cx.OnQuitRequest(onQuitRequest)
		}
		return root(cx)
	})
	app.WaitFor("id:dex-workspace", 15*time.Second)
	return app
}

func TestUserSwitchesMacWorkspaceFromTray(t *testing.T) {
	t.Parallel()
	app := startMacRemoteWorkspace(t, nil)
	if app.CloseWindow() {
		t.Fatal("the main window must stay open for the tray menu to restore it")
	}

	app.ClickTrayTitle("Dex", core.MouseButtonRight)
	before := len(app.Window)
	app.ChoosePopup("Switch Workspace")

	if !slices.ContainsFunc(app.Window[before:], func(w nsgotest.WindowRequest) bool {
		return w.Action == nsgotest.WindowOrderFront
	}) {
		t.Fatal("Switch Workspace did not restore the main window")
	}
	app.Find("text:Switch Workspace")
	app.Press("role:button Back to workspace")
	app.Find("id:dex-workspace")
}

func TestUserQuitsDexFromMacTray(t *testing.T) {
	t.Parallel()
	var requests int
	app := startMacRemoteWorkspace(t, func(*core.QuitRequest) { requests++ })

	app.ClickTrayTitle("Dex", core.MouseButtonRight)
	app.ChoosePopup("Quit Dex")

	if requests != 1 || app.Quits != 1 {
		t.Fatalf("Quit Dex sent %d quit requests and quit %d times, want one of each", requests, app.Quits)
	}
}

func TestUserChecksForUpdatesOnlyInSelfManagedBuilds(t *testing.T) {
	t.Parallel()
	for _, managed := range []core.UpdaterManaged{core.UpdaterSelf, core.UpdaterDevelopment, core.UpdaterStore} {
		app := startMacDesktop(t, func(cx *core.Scope) core.Node {
			setupMacDesktop(cx, func() bool { return true }, func() bool { return false }, func(string) {}, func() {}, func() {})
			return core.View{}
		}, nsgotest.UpdaterState(core.UpdaterState{Managed: managed}))
		app.ClickTrayTitle("Dex", core.MouseButtonRight)
		const label = "Check for Updates…"
		isUpdate := func(item nsgotest.MenuItem) bool { return item.Label == label }
		present := slices.ContainsFunc(app.PopupMenu, isUpdate)
		inAppMenu := slices.ContainsFunc(app.Menu[0].Items, isUpdate)
		if want := managed == core.UpdaterSelf; present != want || inAppMenu != want {
			t.Fatalf("updater %v: update item in tray=%t, in application menu=%t, want %t", managed, present, inAppMenu, want)
		}
		if present {
			app.ChoosePopup(label)
			if !slices.Equal(app.UpdateChecks, []bool{false}) {
				t.Fatalf("update checks: %v, want one interactive check", app.UpdateChecks)
			}
		}
	}
}

func assertMacTitleBar(t *testing.T, app *nsgotest.App, style core.TitleBarStyle, height core.Points) {
	t.Helper()
	for _, request := range slices.Backward(app.Window) {
		if request.Action == nsgotest.WindowSetTitleBar {
			if request.TitleBar != style || request.Height != height {
				t.Fatalf("title bar (%v, %v), want (%v, %v)", request.TitleBar, request.Height, style, height)
			}
			return
		}
	}
	t.Fatal("no title bar configuration")
}

func TestUserGetsMergedMacChromeOnlyForCompatibleRemoteWorkspace(t *testing.T) {
	t.Parallel()
	app := startMacRemoteWorkspace(t, nil)
	assertMacTitleBar(t, app, desktop.TitleBarSystem, 0)
	if !slices.ContainsFunc(app.Window, func(w nsgotest.WindowRequest) bool {
		return w.Action == nsgotest.WindowSetMaterial && w.Material == core.WindowMaterialSidebar
	}) {
		t.Fatal("sidebar window material not requested")
	}
	const web = "id:dex-workspace"
	app.Emit(web, "hostMessage", `{"op":"ready","commands":true}`)
	assertMacTitleBar(t, app, desktop.TitleBarSystem, 0)
	app.Emit(web, "hostMessage", `{"op":"ready","commands":true,"chrome":true}`)
	assertMacTitleBar(t, app, core.TitleBarHidden, 48)

	assertInset := func(want macTitleBarState) {
		t.Helper()
		for _, command := range slices.Backward(app.Find(web).NativeCommands) {
			var event struct {
				Name   string           `json:"name"`
				Detail macTitleBarState `json:"detail"`
			}
			if raw, ok := command.Args.(string); ok && json.Unmarshal([]byte(raw), &event) == nil && event.Name == "dex-native-titlebar" {
				if event.Detail != want {
					t.Fatalf("Web title bar %+v, want %+v", event.Detail, want)
				}
				return
			}
		}
		t.Fatal("Web did not receive a title bar event")
	}
	// The ready message arrives before AppKit has reported the merged title bar geometry.
	assertInset(macTitleBarState{Left: 78, Merged: true})
	mac := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, WindowMaterial: core.WindowMaterialSidebar}
	mac.TitleBar = core.Edges{Top: 48, Left: 82}
	app.SetEnvironment(mac)
	assertInset(macTitleBarState{Left: 82, Merged: true, Material: true})
	mac.TitleBar = core.Edges{}
	mac.FullScreen = true
	app.SetEnvironment(mac)
	assertInset(macTitleBarState{Merged: true, Material: true})
	app.Emit(web, "hostMessage", `{"op":"unready"}`)
	assertMacTitleBar(t, app, desktop.TitleBarSystem, 0)
	app.Emit(web, "hostMessage", `{"op":"ready","chrome":true}`)
	assertMacTitleBar(t, app, core.TitleBarHidden, 48)
	app.Emit(web, "hostReset", nil)
	assertMacTitleBar(t, app, desktop.TitleBarSystem, 0)

	app.ChooseMenu("Dex", "Switch Workspace…")
	assertMacTitleBar(t, app, core.TitleBarHidden, 48)
	spacer := func() *nsgotest.View { return app.Find("id:connection-title-bar") }
	mac.FullScreen = false
	mac.TitleBar = core.Edges{Top: 48, Left: 78}
	app.SetEnvironment(mac)
	if view := spacer(); view.Bounds().Size.Height != 48 || view.Props.WindowDrag != core.WindowDragOn {
		t.Fatalf("connection drag area: bounds %+v, drag %v", view.Bounds(), view.Props.WindowDrag)
	}
	mac.TitleBar = core.Edges{}
	mac.FullScreen = true
	app.SetEnvironment(mac)
	if view := app.FindMounted("id:connection-title-bar"); view.Bounds().Size.Height != 0 {
		t.Fatalf("fullscreen connection drag area: %+v", view.Bounds())
	}
}

func TestUserGetsMacMenusForCompatibleWorkspace(t *testing.T) {
	t.Parallel()
	var cx *core.Scope
	var events []struct {
		name   string
		detail any
	}
	host := workspaceHost{target: "https://old.example"}
	send := func(name string, detail any) {
		if name != "dex-native-command" && name != "dex-native-command-host" {
			return
		}
		events = append(events, struct {
			name   string
			detail any
		}{name, detail})
	}
	app := startMacDesktop(t, func(scope *core.Scope) core.Node {
		cx = scope
		commandsReady := core.NewSignal(cx, false)
		host.onCommands = commandsReady.Set
		host.onAppearance = cx.SetAppearance
		host.send = send
		setupMacDesktop(cx, func() bool { return true }, commandsReady.Get, host.sendCommand, func() {}, func() {})
		return core.View{}
	})

	var notices nativeNotifications
	receive := func(raw string) {
		app.Post(func() { host.receive(cx, nil, &notices, raw) })
		app.Settle()
	}
	commands := []struct{ menu, label, shortcut, command string }{
		{"Dex", "Settings…", "mod+,", "settings"},
		{"File", "Open Board", "mod+shift+b", "board"},
		{"View", "Search…", "mod+k", "search"},
		{"View", "Toggle Sidebar", `mod+\`, "toggleSidebar"},
	}
	item := func(menu, label string) nsgotest.MenuItem {
		t.Helper()
		for _, group := range app.Menu {
			if group.Label == menu {
				for _, entry := range group.Items {
					if entry.Label == label {
						return entry
					}
				}
			}
		}
		t.Fatalf("missing %s > %s", menu, label)
		return nsgotest.MenuItem{}
	}
	assertCommands := func(ready bool) {
		t.Helper()
		for _, cmd := range commands {
			entry := item(cmd.menu, cmd.label)
			want := ""
			if ready {
				want = cmd.shortcut
			}
			if entry.Disabled == ready || entry.Shortcut != want {
				t.Errorf("%s (%t): disabled=%t, shortcut=%q, want %q", cmd.label, ready, entry.Disabled, entry.Shortcut, want)
			}
		}
	}
	if entry := item("File", "Close Window"); entry.Role != core.MenuClose || entry.HasHandler {
		t.Fatalf("Close Window must use the system action: %+v", entry)
	}
	if !slices.ContainsFunc(app.Menu, func(entry nsgotest.MenuItem) bool { return entry.Role == core.MenuWindowMenu }) {
		t.Fatal("missing the system Window menu")
	}
	assertCommands(false)
	receive(`{"op":"ready"}`)
	assertCommands(false)
	if len(events) != 0 {
		t.Fatalf("older Web received command events: %v", events)
	}
	receive(`{"op":"ready","commands":true}`)
	assertCommands(true)
	if len(events) != 1 || events[0].name != "dex-native-command-host" || events[0].detail != true {
		t.Fatalf("expected one command host acknowledgment, got %v", events)
	}
	for _, cmd := range commands {
		before := len(events)
		app.ChooseMenu(cmd.menu, cmd.label)
		if len(events) != before+1 {
			t.Fatalf("%s must send one command, sent %d", cmd.label, len(events)-before)
		}
		if got := events[before]; got.name != "dex-native-command" || got.detail != cmd.command {
			t.Errorf("%s sent %+v", cmd.label, got)
		}
	}
	for _, step := range []struct {
		value string
		want  core.Appearance
	}{{"dark", core.AppearanceDark}, {"invalid", core.AppearanceDark}, {"light", core.AppearanceLight}, {"system", core.AppearanceSystem}, {"dark", core.AppearanceDark}} {
		receive(`{"op":"appearance","value":"` + step.value + `"}`)
		if app.Appearance != step.want {
			t.Errorf("appearance %s: got %v, want %v", step.value, app.Appearance, step.want)
		}
	}
	receive(`{"op":"unready"}`)
	assertCommands(false)
	receive(`{"op":"ready","commands":true}`)
	assertCommands(true)
	app.Post(func() { host.switchTarget("https://new.example"); host.send = send })
	app.Settle()
	assertCommands(false)
	if app.Appearance != core.AppearanceSystem {
		t.Fatalf("new workspace inherited appearance %v", app.Appearance)
	}
	receive(`{"op":"ready","commands":true}`)
	assertCommands(true)
}

func TestUserClosesQuickAskWithCommandWAndReopensIt(t *testing.T) {
	t.Parallel()
	app := startMacRemoteWorkspace(t, nil)
	app.ChooseMenu("File", "Quick Ask…")
	panel := app.Surface("index:1")
	panel.WaitFor("role:button Reconnect", 10*time.Second)
	panel.Key("mod+w")
	panel.WaitForGone("id:composer", 10*time.Second)
	app.ChooseMenu("File", "Quick Ask…")
	panel.WaitFor("role:button Reconnect", 10*time.Second)
	app.Find("id:dex-workspace")
}

func desktopArtifactFixture(t *testing.T) (data, path string) {
	t.Helper()
	data = t.TempDir()
	dir := filepath.Join(data, "agents", "default", "artifacts")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, "report.pdf")
	if err := os.WriteFile(path, []byte("report"), 0600); err != nil {
		t.Fatal(err)
	}
	return data, path
}

func TestUserRevealsOnlyLocalMacArtifacts(t *testing.T) {
	t.Parallel()
	data, path := desktopArtifactFixture(t)
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		local := &localWorkspace{dataDir: data}
		return ui.Button{Text: "Reveal", OnPress: func() {
			msg := hostMessage{Op: "revealArtifact", BotID: "default", Name: "report.pdf"}
			openDesktopArtifact(cx, "https://other.example", local, msg)
			openDesktopArtifact(cx, localWorkspaceTarget, local, msg)
			msg.Name = "../report.pdf"
			openDesktopArtifact(cx, localWorkspaceTarget, local, msg)
		}}
	})
	app.Press("role:button Reveal")
	if !slices.Equal(app.RevealedFiles, []string{path}) {
		t.Fatalf("revealed paths: %v, want only %s", app.RevealedFiles, path)
	}
}

func TestUserPreviewsOnlyLocalMacArtifactsWhenQuickLookIsAvailable(t *testing.T) {
	t.Parallel()
	data, path := desktopArtifactFixture(t)
	root := core.NewRoot(core.RootOptions{})
	t.Cleanup(root.Dispose)
	tree := core.NewTree(root, core.ApproxTextEngine{})
	tree.Resize(core.Size{Width: 480, Height: 640}, core.Geometry{})
	mac := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}
	tree.SetEnvironment(mac)
	var view *core.Scope
	tree.Mount(func(cx *core.Scope) core.Node {
		view = cx
		return core.View{}
	})
	tree.Commit()
	local := &localWorkspace{dataDir: data}
	msg := hostMessage{Op: "quickLookArtifact", BotID: "default", Name: "report.pdf"}
	openDesktopArtifact(view, localWorkspaceTarget, local, msg)
	if batch := tree.Commit(); batch != nil {
		for _, item := range batch.Items {
			if item.QuickLook != nil {
				t.Fatal("the workspace opened Quick Look without platform support")
			}
		}
	}
	mac.CanQuickLook = true
	tree.SetEnvironment(mac)
	tree.Commit()
	openDesktopArtifact(view, "https://other.example", local, msg)
	openDesktopArtifact(view, localWorkspaceTarget, local, msg)
	var previews []string
	if batch := tree.Commit(); batch != nil {
		for _, item := range batch.Items {
			if item.QuickLook != nil {
				previews = append(previews, item.QuickLook.Paths...)
			}
		}
	}
	if !slices.Equal(previews, []string{path}) {
		t.Fatalf("previewed paths: %v, want only %s", previews, path)
	}
}

func TestUserOnLinuxHasNoDexTray(t *testing.T) {
	t.Parallel()
	// Use a platform with a main window and tray support.
	cx := core.NewRoot(core.RootOptions{Windows: &core.WindowOptions{Width: 480, Height: 640}})
	t.Cleanup(cx.Dispose)
	tree := core.NewTree(cx, core.ApproxTextEngine{})
	tree.SetEnvironment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop})
	tree.Mount(core.AppRoot(func(cx *core.Scope) { cx.SetMainView(root) }))

	batch := tree.Commit()
	if batch == nil {
		t.Fatal("the headless platform did not open the main window")
	}
	for _, item := range batch.Items {
		if item.Tray != nil {
			t.Fatal("Dex registered a tray on Linux")
		}
	}
}

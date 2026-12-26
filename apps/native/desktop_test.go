//go:build !js

package main

import (
	"bytes"
	"image/png"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"
)

func startMacDesktop(t *testing.T, view func(*core.Scope) core.Node, opts ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	if nsgotest.Target() != "" {
		t.Skip("This test uses the headless menu bar and window model.")
	}
	return nsgotest.Start(t, view, append([]nsgotest.Option{nsgotest.Size(1120, 760)}, append(opts, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))...)...)
}

func TestUserGetsAnIconOnlyMacTray(t *testing.T) {
	t.Parallel()
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		setupMacDesktop(cx, func() bool { return false }, func(string) {}, func() {}, func() {})
		return core.View{}
	})

	tray := app.Tray("index:0")
	if tray.Title != "" || tray.Tooltip != "Dex" || !tray.Template || tray.HasView {
		t.Fatalf("expected an icon-only Dex template tray, got title=%q tooltip=%q template=%t customView=%t",
			tray.Title, tray.Tooltip, tray.Template, tray.HasView)
	}
	icon, err := png.Decode(bytes.NewReader(tray.Icon))
	if err != nil {
		t.Fatalf("tray icon is not a PNG: %v", err)
	}
	bounds := icon.Bounds()
	if bounds.Dx() != 36 || bounds.Dy() != 36 {
		t.Fatalf("tray icon is %v, want 36×36 pixels for the 18-point slot", bounds.Size())
	}
	var solid, transparent int
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, a := icon.At(x, y).RGBA()
			if r != 0 || g != 0 || b != 0 {
				t.Fatal("tray template must use black and alpha only")
			}
			if a == 0 {
				transparent++
			}
			if a == 0xffff {
				solid++
			}
		}
	}
	if transparent < bounds.Dx()*bounds.Dy()/4 || solid == 0 {
		t.Fatalf("tray template has %d transparent and %d opaque pixels", transparent, solid)
	}
}

func TestUserClosesAndRestoresMacWorkspace(t *testing.T) {
	t.Setenv("DEX_DATA_DIR", t.TempDir())
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		if err := cx.Storage().SetItem(savedOriginKey, localWorkspaceTarget); err != nil {
			t.Fatal(err)
		}
		return root(cx)
	})
	workspace := app.WaitFor("id:workspace-shell", 15*time.Second).ID
	assertMacTitleBarHeight(t, app, 48)

	if app.CloseWindow() {
		t.Fatal("closing the main window destroyed it instead of hiding it")
	}
	if len(app.Window) == 0 || app.Window[len(app.Window)-1].Action != nsgotest.WindowHide {
		t.Fatal("closing the main window did not hide it")
	}
	if app.Quits != 0 {
		t.Fatal("closing the main window quit Dex")
	}

	app.ClickTrayIndex(0, core.MouseButtonLeft)
	if app.Window[len(app.Window)-1].Action != nsgotest.WindowOrderFront {
		t.Fatal("clicking Dex in the menu bar did not restore the main window")
	}
	if got := app.Find("id:workspace-shell").ID; got != workspace {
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
	app.WaitFor("id:workspace-shell", 15*time.Second)
	return app
}

func TestUserSwitchesMacWorkspaceFromTray(t *testing.T) {
	t.Parallel()
	app := startMacRemoteWorkspace(t, nil)
	if app.CloseWindow() {
		t.Fatal("the main window must stay open for the tray menu to restore it")
	}

	app.ClickTrayIndex(0, core.MouseButtonRight)
	before := len(app.Window)
	app.ChoosePopup("Switch Workspace")

	if !slices.ContainsFunc(app.Window[before:], func(w nsgotest.WindowRequest) bool {
		return w.Action == nsgotest.WindowOrderFront
	}) {
		t.Fatal("Switch Workspace did not restore the main window")
	}
	app.WaitFor("id:workspace-switcher-dialog", 10*time.Second)
	app.Find("text:Switch Workspace")
	app.Key("escape")
	app.WaitForGone("id:workspace-switcher-dialog", 10*time.Second)
	app.Find("id:workspace-shell")
}

func TestUserQuitsDexFromMacTray(t *testing.T) {
	t.Parallel()
	var requests int
	app := startMacRemoteWorkspace(t, func(*core.QuitRequest) { requests++ })

	app.ClickTrayIndex(0, core.MouseButtonRight)
	app.ChoosePopup("Quit Dex")

	if requests != 1 || app.Quits != 1 {
		t.Fatalf("Quit Dex sent %d quit requests and quit %d times, want one of each", requests, app.Quits)
	}
}

func TestUserChecksForUpdatesOnlyInSelfManagedBuilds(t *testing.T) {
	t.Parallel()
	for _, managed := range []core.UpdaterManaged{core.UpdaterSelf, core.UpdaterPage, core.UpdaterDevelopment, core.UpdaterStore} {
		app := startMacDesktop(t, func(cx *core.Scope) core.Node {
			setupMacDesktop(cx, func() bool { return false }, func(string) {}, func() {}, func() {})
			return core.View{}
		}, nsgotest.UpdaterState(core.UpdaterState{Managed: managed}))
		app.ClickTrayIndex(0, core.MouseButtonRight)
		const label = "Check for Updates…"
		isUpdate := func(item nsgotest.MenuItem) bool { return item.Label == label }
		present := slices.ContainsFunc(app.PopupMenu, isUpdate)
		inAppMenu := slices.ContainsFunc(app.Menu[0].Items, isUpdate)
		if want := managed == core.UpdaterSelf || managed == core.UpdaterPage; present != want || inAppMenu != want {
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

func assertMacTitleBar(t *testing.T, app *nsgotest.App) {
	t.Helper()
	assertMacTitleBarHeight(t, app, 52)
}

func assertMacTitleBarHeight(t *testing.T, app *nsgotest.App, height core.Points) {
	t.Helper()
	for _, request := range slices.Backward(app.Window) {
		if request.Action == nsgotest.WindowSetTitleBar {
			if request.TitleBar != core.TitleBarHidden || request.Height != height {
				t.Fatalf("title bar (%v, %v), want (%v, %v)", request.TitleBar, request.Height, core.TitleBarHidden, height)
			}
			return
		}
	}
	t.Fatal("no title bar configuration")
}

func TestUserKeepsNativeMacChromeAcrossWorkspaceSwitch(t *testing.T) {
	t.Parallel()
	app := startMacRemoteWorkspace(t, nil)
	assertMacTitleBar(t, app)
	if !slices.ContainsFunc(app.Window, func(w nsgotest.WindowRequest) bool {
		return w.Action == nsgotest.WindowSetMaterial && w.Material == core.WindowMaterialSidebar
	}) {
		t.Fatal("sidebar window material not requested")
	}
	app.FindMounted(workspaceView)
	app.ChooseMenu("Dex", "Switch Workspace…")
	app.WaitFor("id:workspace-switcher-dialog", 10*time.Second)
	assertMacTitleBar(t, app)
	app.Find("id:workspace-shell")
}

func TestUserGetsMacMenusForCompatibleWorkspace(t *testing.T) {
	t.Parallel()
	var events []string
	var setReady func(bool)
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		ready := core.NewSignal(cx, false)
		setReady = ready.Set
		setupMacDesktop(cx, ready.Get, func(name string) { events = append(events, name) }, func() {}, func() {})
		return core.View{}
	})
	commands := []struct{ menu, label, shortcut, command string }{
		{"Dex", "Settings…", "mod+,", "settings"},
		{"File", "New Session", "mod+n", "new-session"},
		{"View", "Sessions…", "mod+j", "switcher"},
		{"File", "Open Board", "mod+shift+b", "board"},
		{"View", "Search…", "mod+k", "search"},
		{"View", "Toggle Sidebar", "mod+b", "toggle-sidebar"},
		{"View", "Toggle Sessions", "mod+alt+b", "toggle-session-rail"},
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
	app.Post(func() { setReady(true) })
	app.Settle()
	assertCommands(true)
	for _, cmd := range commands {
		events = nil
		app.ChooseMenu(cmd.menu, cmd.label)
		if !slices.Equal(events, []string{cmd.command}) {
			t.Errorf("%s sent %v, want %s", cmd.label, events, cmd.command)
		}
	}
	app.Post(func() { setReady(false) })
	app.Settle()
	assertCommands(false)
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
	app.Find("id:workspace-shell")
}

func desktopArtifactFixture(t *testing.T) (data, id, path string) {
	t.Helper()
	data = t.TempDir()
	id, path = writeVersionNote(t, data, "default", "report.pdf")
	return data, id, path
}

func TestUserRevealsOnlyLocalMacArtifacts(t *testing.T) {
	t.Parallel()
	data, id, path := desktopArtifactFixture(t)
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		local := &localWorkspace{dataDir: data}
		return ui.Button{Text: "Reveal", OnPress: func() {
			msg := hostMessage{Op: "revealArtifact", ArtifactID: id, Version: 1}
			openDesktopArtifact(cx, "https://other.example", local, msg)
			openDesktopArtifact(cx, localWorkspaceTarget, local, msg)
			msg.ArtifactID = "../" + id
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
	data, id, path := desktopArtifactFixture(t)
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
	msg := hostMessage{Op: "quickLookArtifact", ArtifactID: id, Version: 1}
	openDesktopArtifact(view, localWorkspaceTarget, local, msg)
	if batch := tree.Commit(); batch != nil {
		for _, item := range batch.Items {
			if item.QuickLook() != nil {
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
			if req := item.QuickLook(); req != nil {
				previews = append(previews, req.Paths...)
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
		if item.Tray() != nil {
			t.Fatal("Dex registered a tray on Linux")
		}
	}
}

func TestUserSeesUnavailableMacShortcutsInTray(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		option    nsgotest.Option
		show, ask string
	}{
		{"conflict", nsgotest.HotKeyTaken("ctrl+alt+meta+d"), "Show Dex (⌃⌥⌘D is in use)", "Quick Ask…"},
		{"unsupported", nsgotest.HotKeyUnsupported("ctrl+alt+meta+space"), "Show Dex", "Quick Ask… (⌃⌥⌘Space is unavailable)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var asks int
			app := startMacDesktop(t, func(cx *core.Scope) core.Node {
				setupMacDesktop(cx, func() bool { return false }, func(string) {}, func() {}, func() { asks++ })
				return core.View{}
			}, tc.option)
			app.ClickTrayIndex(0, core.MouseButtonRight)
			for i, want := range []string{tc.show, tc.ask} {
				item := app.PopupMenu[i]
				if item.Label != want || item.Disabled || item.Shortcut != "" {
					t.Fatalf("tray item %d = %+v, want enabled %q without a menu shortcut", i, item, want)
				}
			}
			app.ChoosePopup(tc.show)
			if app.Window[len(app.Window)-1].Action != nsgotest.WindowOrderFront {
				t.Fatal("Show Dex did not focus the main window")
			}
			app.ClickTrayIndex(0, core.MouseButtonRight)
			app.ChoosePopup(tc.ask)
			if asks != 1 {
				t.Fatalf("Quick Ask opened %d times from the tray, want one", asks)
			}
			before := len(app.Window)
			if tc.name == "conflict" {
				app.HotKey("ctrl+alt+meta+space")
				if asks != 2 {
					t.Fatalf("Quick Ask opened %d times, want one additional shortcut response", asks)
				}
			} else {
				app.HotKey("ctrl+alt+meta+d")
				if requests := app.Window[before:]; len(requests) != 1 || requests[0].Action != nsgotest.WindowOrderFront {
					t.Fatalf("Show Dex shortcut requests = %+v, want one focus request", requests)
				}
			}
		})
	}
}

func TestUserGetsMacDockMenu(t *testing.T) {
	t.Parallel()
	var events []string
	var settings, asks int
	var setReady func(bool)
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		ready := core.NewSignal(cx, false)
		setReady = ready.Set
		setupMacDesktop(
			cx,
			ready.Get,
			func(name string) { events = append(events, name) },
			func() { settings++ },
			func() { asks++ },
		)
		return core.View{}
	})

	wantLabels := []string{"New Session", "Quick Ask…", "Open Board", "", "Switch Workspace…"}
	if len(app.DockMenu) != len(wantLabels) {
		t.Fatalf("dock menu = %+v, want %d items", app.DockMenu, len(wantLabels))
	}
	for i, want := range wantLabels {
		item := app.DockMenu[i]
		if want == "" {
			if !item.Separator {
				t.Fatalf("dock item %d = %+v, want separator", i, item)
			}
			continue
		}
		wantDisabled := i == 0 || i == 2
		if item.Label != want || item.Disabled != wantDisabled || item.Shortcut != "" {
			t.Fatalf("dock item %d (ready=false) = %+v, want label=%q disabled=%t no shortcut", i, item, want, wantDisabled)
		}
	}

	app.Post(func() { setReady(true) })
	app.Settle()

	for _, i := range []int{0, 2} {
		if app.DockMenu[i].Disabled {
			t.Fatalf("dock item %q stayed disabled when ready", app.DockMenu[i].Label)
		}
	}

	for _, tc := range []struct {
		label   string
		command string
	}{
		{"New Session", "new-session"},
		{"Open Board", "board"},
	} {
		events = nil
		before := len(app.Window)
		app.ChooseDockMenu(tc.label)
		if !slices.Equal(events, []string{tc.command}) {
			t.Errorf("dock %q sent %v, want [%s]", tc.label, events, tc.command)
		}
		if !slices.ContainsFunc(app.Window[before:], func(w nsgotest.WindowRequest) bool {
			return w.Action == nsgotest.WindowOrderFront
		}) {
			t.Errorf("dock %q did not focus the main window", tc.label)
		}
	}

	app.ChooseDockMenu("Quick Ask…")
	if asks != 1 {
		t.Fatalf("Quick Ask opened %d times, want 1", asks)
	}

	before := len(app.Window)
	app.ChooseDockMenu("Switch Workspace…")
	if settings != 1 {
		t.Fatalf("Switch Workspace opened %d times, want 1", settings)
	}
	if !slices.ContainsFunc(app.Window[before:], func(w nsgotest.WindowRequest) bool {
		return w.Action == nsgotest.WindowOrderFront
	}) {
		t.Fatal("Switch Workspace did not focus the main window")
	}
}

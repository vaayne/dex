package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func lastGeometryEvent(t *testing.T, app *nsgotest.App) hostCapabilitiesPayload {
	t.Helper()
	var last hostCapabilitiesPayload
	found := false
	for _, cmd := range app.FindMounted(workspaceView).NativeCommands {
		var event struct {
			Name   string         `json:"name"`
			Detail jsontext.Value `json:"detail"`
		}
		if raw, ok := cmd.Args.(string); ok && json.Unmarshal([]byte(raw), &event) == nil && event.Name == "dex-native-geometry" {
			var g hostCapabilitiesPayload
			if err := json.Unmarshal(event.Detail, &g); err != nil {
				t.Fatalf("invalid geometry JSON %s: %v", event.Detail, err)
			}
			last = g
			found = true
		}
	}
	if !found {
		t.Fatal("expected at least one dex-native-geometry command")
	}
	return last
}

func nativeNavReady(app *nsgotest.App) {
	app.Emit(workspaceView, "hostMessage", `{"op":"ready","embedded":false,"nativeNav":true}`)
}

func TestSlimNativeShellMacDesktopSidebar(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("This test uses the headless macOS host.")
	}
	env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, TitleBar: core.Edges{Top: 52, Left: 80}}
	app := startMacRemoteWorkspace(t, nil)
	app.SetEnvironment(env)
	wsID := app.FindMounted(workspaceView).ID

	// Legacy ready (no nativeNav flag) keeps thin WebView mode with no native sidebar.
	thinReady(app)
	if app.Exists("id:native-sidebar") {
		t.Fatal("legacy ready should not mount the native sidebar")
	}
	g := lastGeometryEvent(t, app)
	if g.NativeNav || g.SidebarOpen != nil {
		t.Fatalf("legacy geometry should omit nativeNav fields, got %+v", g)
	}

	// Native-nav ready mounts the sidebar without recreating the WebView.
	nativeNavReady(app)
	app.WaitFor("id:native-sidebar", 5*time.Second)
	if got := app.FindMounted(workspaceView).ID; got != wsID {
		t.Fatal("enabling native nav remounted the WebView")
	}
	collapse := app.Find("id:native-sidebar-collapse").Bounds()
	if centerY := collapse.Origin.Y + collapse.Size.Height/2; centerY != 26 || collapse.Origin.X < 80 || collapse.Size.Width != 32 || collapse.Size.Height != 32 {
		t.Fatalf("native-sidebar-collapse bounds = %+v, want 32x32, centerY=26 and x>=80", collapse)
	}
	search := app.Find("id:native-nav-search").Bounds()
	if search.Origin.Y != 46 {
		t.Fatalf("native-nav-search bounds = %+v, want y=46", search)
	}
	g = lastGeometryEvent(t, app)
	if !g.NativeNav || g.SidebarOpen == nil || !*g.SidebarOpen {
		t.Fatalf("expected nativeNav=true sidebarOpen=true, got %+v", g)
	}
	if g.TrafficLightWidth != nil {
		t.Fatalf("expected trafficLightWidth omitted while native sidebar is open, got %v", *g.TrafficLightWidth)
	}

	app.Press("id:native-nav-board")
	if !webCommand(app, "dex-native-navigate", `"/board"`) {
		t.Fatal("Board click did not navigate Web to /board")
	}
	app.Press("id:native-nav-artifacts")
	if !webCommand(app, "dex-native-navigate", `"/artifacts"`) {
		t.Fatal("Artifacts click did not navigate Web to /artifacts")
	}
	app.Press("id:native-nav-automations")
	if !webCommand(app, "dex-native-navigate", `"/automations"`) {
		t.Fatal("Automations click did not navigate Web to /automations")
	}
	app.Press("id:native-nav-integrations")
	if !webCommand(app, "dex-native-navigate", `"/integrations"`) {
		t.Fatal("Integrations click did not navigate Web to /integrations")
	}
	app.Press("id:native-nav-settings")
	if !webCommand(app, "dex-native-navigate", `"/settings/general"`) {
		t.Fatal("Settings click did not navigate Web to /settings/general")
	}
	app.Press("id:native-nav-search")
	if !webCommand(app, "dex-native-command", `"search"`) {
		t.Fatal("Search click did not emit search command")
	}
	app.Press("id:native-nav-new-bot")
	if !webCommand(app, "dex-native-command", `"new-bot"`) {
		t.Fatal("New Bot click did not emit new-bot command")
	}
	app.Press("id:native-nav-quota")
	if !webCommand(app, "dex-native-command", `"quota"`) {
		t.Fatal("Quota click did not emit quota command")
	}

	// Collapsing via sidebar button updates geometry and restores trafficLightWidth.
	app.Press("id:native-sidebar-collapse")
	app.WaitForGone("id:native-sidebar", 5*time.Second)
	if got := app.FindMounted(workspaceView).ID; got != wsID {
		t.Fatalf("collapsing sidebar remounted the WebView: got %v, want %v", got, wsID)
	}
	g = lastGeometryEvent(t, app)
	if !g.NativeNav || g.SidebarOpen == nil || *g.SidebarOpen {
		t.Fatalf("expected sidebarOpen=false after collapse, got %+v", g)
	}
	if g.TrafficLightWidth == nil || *g.TrafficLightWidth != 80 {
		t.Fatalf("expected trafficLightWidth=80 while sidebar is collapsed, got %+v", g.TrafficLightWidth)
	}

	// Re-opening from Web's toggleSidebar message restores the sidebar.
	app.Emit(workspaceView, "hostMessage", `{"op":"toggleSidebar"}`)
	app.WaitFor("id:native-sidebar", 5*time.Second)

	// Workspace switcher button opens the native switcher dialog.
	app.Press("id:native-nav-workspace")
	app.WaitFor("id:workspace-switcher-dialog", 5*time.Second)
}

func TestValidNavRoute(t *testing.T) {
	t.Parallel()
	for _, route := range []string{"/bots", "/board", "/artifacts", "/automations", "/integrations", "/settings", "/settings/general", "/b/default", "/b/default/bot", "/b/default/s/42"} {
		if !validNavRoute(route) {
			t.Errorf("validNavRoute(%q) = false, want true", route)
		}
	}
	for _, route := range []string{"", "/", "/b/default/other", "/b/../bot", "/b/default/bot/extra"} {
		if validNavRoute(route) {
			t.Errorf("validNavRoute(%q) = true, want false", route)
		}
	}
}

func TestSlimNativeShellIOSAndAndroidPhoneTabBar(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("This test uses the headless mobile host.")
	}
	for _, tc := range []struct {
		name              string
		os                core.OS
		wantBottomVisible core.Points
	}{
		{"ios", core.OSIOS, 34 + defaultIOSTabBarHeight},
		{"android", core.OSAndroid, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DEX_DATA_DIR", t.TempDir())
			env := core.Environment{
				OS:       tc.os,
				Idiom:    core.IdiomPhone,
				SafeArea: core.Edges{Top: 47, Bottom: 34},
			}
			app := nsgotest.Start(t, root, nsgotest.Size(390, 844),
				nsgotest.Environment(env),
				nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
			wsID := app.WaitFor(workspaceView, 15*time.Second).ID
			nativeNavReady(app)
			app.WaitUntil(5*time.Second, func() bool {
				return len(app.QueryMounted("id:native-tab-bar")) > 0
			})

			g := lastGeometryEvent(t, app)
			if !g.NativeNav || g.Bottom != tc.wantBottomVisible {
				t.Fatalf("%s visible tab bar geometry = %+v, want bottom=%v", tc.name, g, tc.wantBottomVisible)
			}

			app.SelectTab("id:native-tab-bar", 1)
			if !webCommand(app, "dex-native-navigate", `"/board"`) {
				t.Fatal("Board tab did not navigate to /board")
			}
			app.SelectTab("id:native-tab-bar", 2)
			if !webCommand(app, "dex-native-navigate", `"/integrations"`) {
				t.Fatal("Integrations tab did not navigate to /integrations")
			}
			app.SelectTab("id:native-tab-bar", 3)
			if !webCommand(app, "dex-native-navigate", `"/settings"`) {
				t.Fatal("Settings tab did not navigate to /settings")
			}

			// Secondary route hides the tab bar and restores normal bottom safe area.
			app.Emit(workspaceView, "hostMessage", `{"op":"routeState","path":"/b/default","tabRoot":false,"overlays":0,"providerErrors":0}`)
			app.WaitUntil(5*time.Second, func() bool {
				return len(app.QueryMounted("id:native-tab-bar")) == 0
			})
			if got := app.FindMounted(workspaceView).ID; got != wsID {
				t.Fatal("hiding tab bar remounted the WebView")
			}
			if g := lastGeometryEvent(t, app); g.Bottom != 34 {
				t.Fatalf("expected restored bottom=34 on subpage, got %v", g.Bottom)
			}

			// Tab root with overlay open keeps tab bar hidden.
			app.Emit(workspaceView, "hostMessage", `{"op":"routeState","path":"/board","tabRoot":true,"overlays":1,"providerErrors":0}`)
			if len(app.QueryMounted("id:native-tab-bar")) != 0 {
				t.Fatal("tab bar should stay hidden when a Web overlay is open")
			}

			// Closing overlay reveals tab bar again.
			app.Emit(workspaceView, "hostMessage", `{"op":"routeState","path":"/board","tabRoot":true,"overlays":0,"providerErrors":0}`)
			app.WaitUntil(5*time.Second, func() bool {
				return len(app.QueryMounted("id:native-tab-bar")) > 0
			})

			// Keyboard open hides tab bar.
			env.KeyboardHeight = 280
			app.SetEnvironment(env)
			app.WaitUntil(5*time.Second, func() bool {
				return len(app.QueryMounted("id:native-tab-bar")) == 0
			})
			env.KeyboardHeight = 0
			app.SetEnvironment(env)
			app.WaitUntil(5*time.Second, func() bool {
				return len(app.QueryMounted("id:native-tab-bar")) > 0
			})

			// Hardware Back on Android respects Web canGoBack.
			if tc.os == core.OSAndroid {
				app.Emit(workspaceView, "hostMessage", `{"op":"canGoBack","canGoBack":true}`)
				app.Back()
				if webCommandCount(app, "dex-native-back", "true") != 1 || app.BackUnhandled != 0 {
					t.Fatal("Android Back did not reach Web subpage")
				}
				app.Emit(workspaceView, "hostMessage", `{"op":"canGoBack","canGoBack":false}`)
				app.Back()
				if app.BackUnhandled != 1 {
					t.Fatal("Android Back at root should pass through to OS")
				}
			}
		})
	}
}

func TestSlimNativeShellTabletSidebar(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("This test uses the headless tablet host.")
	}
	for _, tc := range []struct {
		name string
		os   core.OS
	}{
		{"ios", core.OSIOS},
		{"android", core.OSAndroid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DEX_DATA_DIR", t.TempDir())
			env := core.Environment{
				OS:       tc.os,
				Idiom:    core.IdiomTablet,
				SafeArea: core.Edges{Top: 24, Bottom: 20, Left: 16},
			}
			app := nsgotest.Start(t, root, nsgotest.Size(1024, 768),
				nsgotest.Environment(env),
				nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
			app.WaitFor(workspaceView, 15*time.Second)
			nativeNavReady(app)
			app.WaitFor("id:native-sidebar", 5*time.Second)
			if app.Exists("id:native-tab-bar") {
				t.Fatal("tablet viewport should mount sidebar, not bottom tab bar")
			}
			g := lastGeometryEvent(t, app)
			if !g.NativeNav || g.SidebarOpen == nil || !*g.SidebarOpen || g.Left != 0 {
				t.Fatalf("tablet sidebar geometry = %+v, want nativeNav=true sidebarOpen=true left=0", g)
			}
		})
	}
}

func TestMacLaunchAtLoginMenuItemToggles(t *testing.T) {
	t.Parallel()
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		setupMacDesktop(cx, func() bool { return true }, func(string) {}, func() {}, func() {})
		return core.View{}
	})

	app.ClickTrayIndex(0, core.MouseButtonRight)
	found := false
	for _, item := range app.PopupMenu {
		if item.Label == "Launch at Login" {
			found = true
			if !item.Checkable || item.Checked {
				t.Fatalf("expected unchecked checkable Launch at Login item, got %+v", item)
			}
		}
	}
	if !found {
		t.Fatalf("Launch at Login missing from tray menu: %+v", app.PopupMenu)
	}
	app.ChoosePopup("Launch at Login")
	app.ClickTrayIndex(0, core.MouseButtonRight)
	for _, item := range app.PopupMenu {
		if item.Label == "Launch at Login" && !item.Checked {
			t.Fatalf("expected Launch at Login to toggle on, got %+v", item)
		}
	}
}

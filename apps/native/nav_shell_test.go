package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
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
	for _, route := range []string{"/bots", "/projects", "/board", "/artifacts", "/automations", "/integrations", "/settings", "/settings/general", "/b/default", "/b/default/bot", "/b/default/s/42"} {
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

func TestMacWorkspaceKeepsDesktopNavigationAcrossWidths(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("This test uses the headless macOS host.")
	}
	app := startMacRemoteWorkspace(t, nil)
	app.SetEnvironment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, TitleBar: core.Edges{Top: 52, Left: 80}})
	id := app.FindMounted(workspaceView).ID
	app.Emit(workspaceView, "hostMessage", `{"op":"ready","nativeNav":true,"phoneChats":true}`)
	for _, width := range []core.Points{1200, 639, 390, 640, 1024} {
		app.Resize(width, 844)
		app.Emit(workspaceView, "hostMessage", `{"op":"routeState","path":"/bots","tabRoot":true}`)
		g := lastGeometryEvent(t, app)
		want := "split"
		if width < 640 {
			want = "drawer"
		}
		if g.Shell != "mac" || g.Navigation != want || g.TitlebarHeight == nil || *g.TitlebarHeight != 52 || !app.Exists("id:native-sidebar") || app.Exists("id:native-tab-bar") || app.Exists("id:native-chats") {
			t.Fatalf("width %v: unexpected Mac chrome %+v", width, g)
		}
		app.Press("id:native-nav-settings")
		if !webCommand(app, "dex-native-navigate", `"/settings/general"`) || app.FindMounted(workspaceView).ID != id {
			t.Fatalf("width %v: changed Mac Settings navigation", width)
		}
	}
}

func TestSlimNativeShellIOSAndAndroidPhoneChats(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("This test uses the headless mobile host.")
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
				Idiom:    core.IdiomPhone,
				SafeArea: core.Edges{Top: 47, Bottom: 34},
			}
			app := nsgotest.Start(t, root, nsgotest.Size(390, 844),
				nsgotest.Environment(env),
				nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
			wsID := app.WaitFor(workspaceView, 15*time.Second).ID
			nativeNavReady(app)
			if len(app.QueryMounted("id:native-chats")) != 0 {
				t.Fatal("old host mounted the preview feed")
			}
			app.Resize(844, 390)
			app.Emit(workspaceView, "hostMessage", `{"op":"ready","nativeNav":true,"phoneChats":true}`)
			app.WaitFor("id:native-sidebar", 5*time.Second)
			if len(app.QueryMounted("id:native-chats")) != 0 {
				t.Fatal("wide viewport mounted the preview feed")
			}
			app.Resize(390, 844)
			if len(app.QueryMounted("id:native-chats")) != 1 {
				t.Fatal("phone did not mount the preview feed")
			}
			app.SelectTab("id:native-tab-bar", 2)
			if !webCommand(app, "dex-native-command", `"board"`) {
				t.Fatal("Board tab did not request the remembered Board view")
			}
			for _, route := range []struct {
				path     string
				tabRoot  bool
				overlays int
			}{
				{"/bots", true, 0}, {"/bots", true, 1}, {"/board", true, 0}, {"/projects", true, 0}, {"/artifacts", false, 0}, {"/settings", false, 0}, {"/integrations", false, 0}, {"/b/default/s/12", false, 0}, {"/b/default", false, 0},
			} {
				app.Emit(workspaceView, "hostMessage", `{"op":"routeState","path":"`+route.path+`","tabRoot":`+strconv.FormatBool(route.tabRoot)+`,"overlays":`+strconv.Itoa(route.overlays)+`}`)
				if got := len(app.QueryMounted("id:native-tab-bar")) > 0; got != (route.tabRoot && route.overlays == 0) {
					t.Fatalf("tabs on %+v = %v", route, got)
				}
				if got := app.FindMounted(workspaceView).ID; got != wsID {
					t.Fatal("WebView remounted")
				}
				if !route.tabRoot && lastGeometryEvent(t, app).Bottom != 34 {
					t.Fatal("lost safe area")
				}
			}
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
			app.Emit(workspaceView, "hostMessage", `{"op":"ready","nativeNav":true,"phoneChats":true}`)
			app.WaitFor("id:native-sidebar", 5*time.Second)
			if app.Exists("id:native-tab-bar") {
				t.Fatal("tablet viewport should mount sidebar, not bottom tab bar")
			}
			g := lastGeometryEvent(t, app)
			if !g.NativeNav || g.SidebarOpen == nil || !*g.SidebarOpen || g.Left != 0 {
				t.Fatalf("tablet sidebar geometry = %+v, want nativeNav=true sidebarOpen=true left=0", g)
			}
			if got := app.Find("id:native-sidebar").Bounds().Size.Width; got != nativeSidebarDefaultWidth {
				t.Fatalf("tablet sidebar width = %v, want %v", got, nativeSidebarDefaultWidth)
			}

			// A short 800x420 viewport (>= 640px wide) stays in desktop sidebar mode instead of phone tabs.
			app.Resize(800, 420)
			if app.Exists("id:native-tab-bar") || !app.Exists("id:native-sidebar") {
				t.Fatal("short 800x420 tablet viewport should keep sidebar instead of switching to phone tabs")
			}
			if g := lastGeometryEvent(t, app); g.Navigation != "split" {
				t.Fatalf("short 800x420 geometry navigation = %q, want split", g.Navigation)
			}

			// Narrow tablets keep the existing Web layout.
			app.Resize(639, 844)
			app.WaitForGone("id:native-sidebar", 5*time.Second)
			if len(app.QueryMounted("id:native-tab-bar")) != 0 || len(app.QueryMounted("id:native-chats")) != 0 {
				t.Fatal("narrow tablet mounted the phone UI")
			}
			if g := lastGeometryEvent(t, app); g.Navigation != "tabs" {
				t.Fatalf("639px geometry navigation = %q, want tabs", g.Navigation)
			}
			app.Resize(640, 844)
			app.WaitFor("id:native-sidebar", 5*time.Second)
			if g := lastGeometryEvent(t, app); g.Navigation != "split" {
				t.Fatalf("640px geometry navigation = %q, want split", g.Navigation)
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

func startNavBotsWorkspace(t *testing.T, env core.Environment, size core.Size, storage map[string]string) *nsgotest.App {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /api/bots", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"bots":[{"id":"default","name":"Dex"},{"id":"coder","name":"Coder"},{"id":"reviewer","name":"Reviewer"}]}`))
	})
	mux.HandleFunc("GET /api/board/attention", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"taskAttention":[{"assigneeBotId":"reviewer","key":"T-1"}],"sessions":[{"botId":"coder","id":1,"main":true,"busy":true}]}`))
	})
	mux.HandleFunc("GET /api/events/held", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"events":[]}`))
	})
	mux.HandleFunc("GET /api/events/stream", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("event: ready\ndata: {}\n\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	initialStorage := map[string]string{savedOriginKey: server.URL}
	maps.Copy(initialStorage, storage)
	app := nsgotest.Start(t, root, nsgotest.Size(size.Width, size.Height),
		nsgotest.Environment(env),
		nsgotest.Storage(initialStorage))
	app.WaitFor("id:workspace-shell", 15*time.Second)
	nativeNavReady(app)
	app.WaitFor("id:native-sidebar", 5*time.Second)
	app.WaitFor("id:native-nav-bot-default", 5*time.Second)
	app.WaitFor("id:native-nav-bot-coder", 5*time.Second)
	app.WaitFor("id:native-nav-bot-reviewer", 5*time.Second)
	return app
}

func effectiveOpacity(v *nsgotest.View) float32 {
	opacity := float32(1)
	for cur := v; cur != nil; cur = cur.Parent {
		opacity *= cur.Style.Opacity
	}
	return opacity
}

func TestUserHidesMacBotSettingsGearUntilHoverOrFocus(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("This test uses the headless macOS host.")
	}

	// Given a macOS desktop workspace with two bots in the expanded native sidebar.
	macEnv := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, TitleBar: core.Edges{Top: 52, Left: 80}}
	app := startNavBotsWorkspace(t, macEnv, core.Size{Width: 1120, Height: 800}, nil)

	defaultGear := func() float32 { return effectiveOpacity(app.Find("id:native-nav-bot-settings-default")) }
	coderGear := func() float32 { return effectiveOpacity(app.Find("id:native-nav-bot-settings-coder")) }

	// Then both bot settings gears are hidden while idle.
	if got := defaultGear(); got != 0 {
		t.Fatalf("idle default bot gear opacity = %v, want 0", got)
	}
	if got := coderGear(); got != 0 {
		t.Fatalf("idle coder bot gear opacity = %v, want 0", got)
	}

	// When hovering one bot row, only that row's gear becomes visible and clickable.
	app.Hover("id:native-nav-bot-default")
	if got := defaultGear(); got != 1 {
		t.Fatalf("hovered default bot gear opacity = %v, want 1", got)
	}
	if got := coderGear(); got != 0 {
		t.Fatalf("unhovered coder bot gear opacity = %v, want 0", got)
	}
	app.Press("id:native-nav-bot-settings-default")
	if !webCommand(app, "dex-native-navigate", `"/b/default/bot"`) {
		t.Fatal("clicking hovered bot gear did not navigate to /b/default/bot")
	}

	// When the pointer leaves, the gear hides again.
	app.HoverOut()
	if got := defaultGear(); got != 0 {
		t.Fatalf("default bot gear opacity after HoverOut = %v, want 0", got)
	}

	// When keyboard focus lands on the bot row or its gear button, that row's gear becomes visible.
	app.Focus("id:native-nav-bot-coder")
	if got := coderGear(); got != 1 {
		t.Fatalf("focused coder bot row gear opacity = %v, want 1", got)
	}
	if got := defaultGear(); got != 0 {
		t.Fatalf("unfocused default bot gear opacity = %v, want 0", got)
	}
	app.Focus("id:native-nav-bot-settings-default")
	if got := defaultGear(); got != 1 {
		t.Fatalf("focused default bot gear opacity = %v, want 1", got)
	}
	app.Focus("id:native-nav-board")
	if got := defaultGear(); got != 0 {
		t.Fatalf("default bot gear opacity after focus moved away = %v, want 0", got)
	}

	// When a bot has an unsaved instructions draft, its gear and unsaved dot stay visible while idle,
	// without occluding the bot's busy or needs status indicators.
	app.Emit(workspaceView, "hostMessage", `{"op":"routeState","path":"/b/default","tabRoot":false,"overlays":0,"providerErrors":0,"dirtyBots":["default","coder","reviewer"]}`)
	app.WaitFor("id:native-nav-bot-dirty-default", 5*time.Second)
	app.WaitFor("id:native-nav-bot-dirty-coder", 5*time.Second)
	app.WaitFor("id:native-nav-bot-dirty-reviewer", 5*time.Second)
	if got := defaultGear(); got != 1 {
		t.Fatalf("dirty default bot gear opacity = %v, want 1", got)
	}
	if got := coderGear(); got != 1 {
		t.Fatalf("dirty coder bot gear opacity = %v, want 1", got)
	}
	for _, id := range []string{"coder", "reviewer"} {
		status := app.Find("id:native-nav-bot-status-" + id).Bounds()
		gear := app.Find("id:native-nav-bot-settings-wrap-" + id).Bounds()
		if statusRight := status.Origin.X + status.Size.Width; statusRight > gear.Origin.X {
			t.Fatalf("dirty %s status (%+v) overlaps gear (%+v)", id, status, gear)
		}
	}

	// Clearing dirty on coder/reviewer restores idle hiding; hovering reveals gear without occluding status.
	app.Emit(workspaceView, "hostMessage", `{"op":"routeState","path":"/b/default","tabRoot":false,"overlays":0,"providerErrors":0,"dirtyBots":["default"]}`)
	if got := coderGear(); got != 0 {
		t.Fatalf("clean coder bot gear opacity = %v, want 0", got)
	}
	for _, id := range []string{"coder", "reviewer"} {
		app.Hover("id:native-nav-bot-" + id)
		status := app.Find("id:native-nav-bot-status-" + id).Bounds()
		gear := app.Find("id:native-nav-bot-settings-wrap-" + id).Bounds()
		if statusRight := status.Origin.X + status.Size.Width; statusRight > gear.Origin.X {
			t.Fatalf("hovered %s status (%+v) overlaps gear (%+v)", id, status, gear)
		}
		app.HoverOut()
	}

	// At minimum sidebar width (180pt inner / 186pt outer), Needs you + dirty gear stay simultaneously visible without overlapping.
	minApp := startNavBotsWorkspace(t, macEnv, core.Size{Width: 1120, Height: 800}, map[string]string{
		"dex.sidebar.width": "180",
	})
	minApp.Emit(workspaceView, "hostMessage", `{"op":"routeState","path":"/b/default","tabRoot":false,"overlays":0,"providerErrors":0,"dirtyBots":["reviewer"]}`)
	minApp.WaitFor("id:native-nav-bot-dirty-reviewer", 5*time.Second)
	if got := effectiveOpacity(minApp.Find("id:native-nav-bot-settings-reviewer")); got != 1 {
		t.Fatalf("min-width dirty reviewer gear opacity = %v, want 1", got)
	}
	minStatus := minApp.Find("id:native-nav-bot-status-reviewer").Bounds()
	minGear := minApp.Find("id:native-nav-bot-settings-wrap-reviewer").Bounds()
	if minStatus.Size.Width <= 0 || minGear.Size.Width <= 0 {
		t.Fatalf("min-width reviewer status (%+v) or gear (%+v) collapsed to zero width", minStatus, minGear)
	}
	if statusRight := minStatus.Origin.X + minStatus.Size.Width; statusRight > minGear.Origin.X {
		t.Fatalf("min-width dirty reviewer status (%+v) overlaps gear (%+v)", minStatus, minGear)
	}

	// Given a touch tablet workspace, the bot settings gear remains visible while idle and is reachable by tap.
	tabletEnv := core.Environment{OS: core.OSIOS, Idiom: core.IdiomTablet, SafeArea: core.Edges{Top: 24, Bottom: 20, Left: 16}}
	tabletApp := startLocalTabletWorkspace(t, tabletEnv)
	if got := effectiveOpacity(tabletApp.Find("id:native-nav-bot-settings-default")); got != 1 {
		t.Fatalf("touch tablet idle bot gear opacity = %v, want 1", got)
	}
	tabletApp.Press("id:native-nav-bot-settings-default")
	if !webCommand(tabletApp, "dex-native-navigate", `"/b/default/bot"`) {
		t.Fatal("tapping touch tablet bot settings gear did not navigate to /b/default/bot")
	}
}

func startLocalTabletWorkspace(t *testing.T, env core.Environment) *nsgotest.App {
	t.Helper()
	t.Setenv("DEX_DATA_DIR", t.TempDir())
	app := nsgotest.Start(t, root, nsgotest.Size(1024, 768),
		nsgotest.Environment(env),
		nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	app.WaitFor(workspaceView, 15*time.Second)
	nativeNavReady(app)
	app.WaitFor("id:native-sidebar", 5*time.Second)
	app.WaitFor("id:native-nav-bot-default", 5*time.Second)
	return app
}

func TestUserResizesMacNativeSidebar(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("This test uses the headless macOS host.")
	}

	// Given a macOS desktop workspace with the native sidebar expanded.
	macEnv := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, TitleBar: core.Edges{Top: 52, Left: 80}}
	app := startNavBotsWorkspace(t, macEnv, core.Size{Width: 1120, Height: 800}, nil)

	sidebarWidth := func(a *nsgotest.App) core.Points {
		return a.Find("id:native-sidebar").Bounds().Size.Width
	}

	// Then the sidebar starts at 266pt (260pt content + 6pt macOS outer inset) with a col-resize handle below the 8pt titlebar drag strip.
	if got := sidebarWidth(app); got != 266 {
		t.Fatalf("initial native sidebar width = %v, want 266", got)
	}
	resizer := app.Find("id:native-sidebar-resizer")
	if resizer.Bounds().Size.Width != 8 {
		t.Fatalf("resizer hit width = %v, want 8", resizer.Bounds().Size.Width)
	}
	if resizer.Style.Cursor != core.CursorColResize {
		t.Fatalf("resizer cursor = %v, want CursorColResize", resizer.Style.Cursor)
	}
	if resizer.Bounds().Origin.Y < 8 {
		t.Fatalf("resizer top = %v, want >= 8 to preserve top macOS window drag strip", resizer.Bounds().Origin.Y)
	}
	// While idle, the resizer keeps its 8pt hit target without drawing a visible border line.
	if app.Exists("id:native-sidebar-resizer-indicator") {
		t.Fatal("resizer indicator should not be mounted while idle")
	}
	app.Hover("id:native-sidebar-resizer")
	if ind := app.Find("id:native-sidebar-resizer-indicator"); ind.Style.Borders.Left != 2 || ind.Style.BorderColors.Left == 0 {
		t.Fatalf("hovered resizer indicator borders=%+v colors=%+v, want left=2 non-zero color", ind.Style.Borders, ind.Style.BorderColors)
	}
	app.HoverOut()
	if app.Exists("id:native-sidebar-resizer-indicator") {
		t.Fatal("resizer indicator should unmount after HoverOut")
	}
	app.Focus("id:native-sidebar-resizer")
	if ind := app.Find("id:native-sidebar-resizer-indicator"); ind.Style.Borders.Left != 2 || ind.Style.BorderColors.Left == 0 {
		t.Fatalf("focused resizer indicator borders=%+v colors=%+v, want left=2 non-zero color", ind.Style.Borders, ind.Style.BorderColors)
	}
	app.Focus("id:native-nav-board")
	if app.Exists("id:native-sidebar-resizer-indicator") {
		t.Fatal("resizer indicator should unmount after focus leaves")
	}
	if top := app.Find("id:mac-titlebar-drag-top").Bounds(); top.Size.Height != 8 {
		t.Fatalf("mac-titlebar-drag-top bounds = %+v, want height 8", top)
	}

	// A single continuous hold-and-reverse drag (+60 then -40 without releasing) follows both directions.
	app.Drag("id:native-sidebar-resizer", core.Point{X: 60, Y: 0}, core.Point{X: -40, Y: 0})
	if got := sidebarWidth(app); got != 226 {
		t.Fatalf("width after single hold-and-reverse drag (+60 -> -40) = %v, want 226", got)
	}

	// When dragging right and left continuously, the sidebar resizes bidirectionally and clamps to 180..380pt content (186..386pt on macOS).
	app.Drag("id:native-sidebar-resizer", core.Point{X: 100, Y: 0})
	if got := sidebarWidth(app); got != 326 {
		t.Fatalf("width after dragging +100 = %v, want 326", got)
	}
	app.Drag("id:native-sidebar-resizer", core.Point{X: -120, Y: 0})
	if got := sidebarWidth(app); got != 206 {
		t.Fatalf("width after dragging -120 = %v, want 206", got)
	}
	app.Drag("id:native-sidebar-resizer", core.Point{X: 300, Y: 0})
	if got := sidebarWidth(app); got != 386 {
		t.Fatalf("width after dragging past max = %v, want 386", got)
	}
	app.Drag("id:native-sidebar-resizer", core.Point{X: -300, Y: 0})
	if got := sidebarWidth(app); got != 186 {
		t.Fatalf("width after dragging past min = %v, want 186", got)
	}

	// When double-clicking the resizer, width resets to default 266pt.
	app.MouseDown("id:native-sidebar-resizer", core.MouseButtonLeft)
	app.MouseUp("id:native-sidebar-resizer", core.MouseButtonLeft)
	app.MouseDown("id:native-sidebar-resizer", core.MouseButtonLeft)
	app.MouseUp("id:native-sidebar-resizer", core.MouseButtonLeft)
	if got := sidebarWidth(app); got != 266 {
		t.Fatalf("width after double-click reset = %v, want 266", got)
	}

	// When using keyboard on the focused resizer, ArrowRight/ArrowLeft/End/Home/Enter work.
	app.Focus("id:native-sidebar-resizer")
	app.Key("right")
	if got := sidebarWidth(app); got != 286 {
		t.Fatalf("width after ArrowRight = %v, want 286", got)
	}
	app.Key("left")
	if got := sidebarWidth(app); got != 266 {
		t.Fatalf("width after ArrowLeft = %v, want 266", got)
	}
	app.Key("end")
	if got := sidebarWidth(app); got != 386 {
		t.Fatalf("width after End = %v, want 386", got)
	}
	app.Key("home")
	if got := sidebarWidth(app); got != 186 {
		t.Fatalf("width after Home = %v, want 186", got)
	}
	app.Key("right")
	if got := sidebarWidth(app); got != 206 {
		t.Fatalf("width after ArrowRight from min = %v, want 206", got)
	}
	app.Key("enter")
	app.WaitForGone("id:native-sidebar", 5*time.Second)

	// When reopened, the remembered width is preserved and traffic light clearance stays intact.
	app.Emit(workspaceView, "hostMessage", `{"op":"toggleSidebar"}`)
	app.WaitFor("id:native-sidebar", 5*time.Second)
	if got := sidebarWidth(app); got != 206 {
		t.Fatalf("width after reopen = %v, want 206", got)
	}
	collapse := app.Find("id:native-sidebar-collapse").Bounds()
	if collapse.Origin.X < 80 {
		t.Fatalf("collapse button X = %v, want >= 80 to clear traffic lights", collapse.Origin.X)
	}

	// Given a restarted app with persisted width in storage, it restores the saved width.
	restoredApp := startNavBotsWorkspace(t, macEnv, core.Size{Width: 1120, Height: 800}, map[string]string{
		"dex.sidebar.width": "320",
	})
	if got := sidebarWidth(restoredApp); got != 326 {
		t.Fatalf("restored width from storage = %v, want 326", got)
	}

	// Given a narrow window with a larger remembered width (360pt stored, 280pt outer displayed),
	// shrinking alone or cancelling a drag preserves the remembered width, while dragging or pressing
	// ArrowLeft starts from the displayed width (280 -> 260 immediately).
	narrowApp := startNavBotsWorkspace(t, macEnv, core.Size{Width: 600, Height: 800}, map[string]string{
		"dex.sidebar.width": "360",
	})
	if got := sidebarWidth(narrowApp); got != 280 {
		t.Fatalf("narrow window rendered width = %v, want 280 (600 - 320 main)", got)
	}
	// Cancelled drag on narrow window restores remembered 360pt when widened.
	narrowResizer := narrowApp.Find("id:native-sidebar-resizer")
	center := narrowResizer.Bounds().Origin
	center.X += narrowResizer.Bounds().Size.Width / 2
	center.Y += narrowResizer.Bounds().Size.Height / 2
	narrowApp.Report(nsgotest.Event{Kind: nsgotest.EventPan, ID: narrowResizer.ID, Phase: core.GestureBegan, Point: core.Point{X: -1}, PagePosition: core.Point{X: center.X - 1, Y: center.Y}})
	narrowApp.Report(nsgotest.Event{Kind: nsgotest.EventPan, ID: narrowResizer.ID, Phase: core.GestureChanged, Point: core.Point{X: -30}, PagePosition: core.Point{X: center.X - 30, Y: center.Y}})
	if got := sidebarWidth(narrowApp); got != 250 {
		t.Fatalf("narrow window live drag width = %v, want 250", got)
	}
	narrowApp.Report(nsgotest.Event{Kind: nsgotest.EventPan, ID: narrowResizer.ID, Phase: core.GestureCancelled, Point: core.Point{X: -30}, PagePosition: core.Point{X: center.X - 30, Y: center.Y}})
	narrowApp.Resize(1120, 800)
	if got := sidebarWidth(narrowApp); got != 366 {
		t.Fatalf("widened window after cancelled drag = %v, want 366 (remembered 360 + 6 inset)", got)
	}
	// Shrinking back and pressing ArrowLeft shrinks immediately from displayed 280 to 260.
	narrowApp.Resize(600, 800)
	if got := sidebarWidth(narrowApp); got != 280 {
		t.Fatalf("re-shrunk window width = %v, want 280", got)
	}
	narrowApp.Focus("id:native-sidebar-resizer")
	narrowApp.Key("left")
	if got := sidebarWidth(narrowApp); got != 260 {
		t.Fatalf("narrow window width after ArrowLeft = %v, want 260 (280 - 20)", got)
	}

	// Dragging left by 20pt on a narrow window also shrinks immediately from displayed 280 to 260.
	narrowDragApp := startNavBotsWorkspace(t, macEnv, core.Size{Width: 600, Height: 800}, map[string]string{
		"dex.sidebar.width": "360",
	})
	if got := sidebarWidth(narrowDragApp); got != 280 {
		t.Fatalf("narrowDragApp initial width = %v, want 280", got)
	}
	narrowDragApp.Drag("id:native-sidebar-resizer", core.Point{X: -20, Y: 0})
	if got := sidebarWidth(narrowDragApp); got != 260 {
		t.Fatalf("narrow window width after dragging -20 = %v, want 260", got)
	}

	// Given a touch tablet workspace, no pointer resizer handle is mounted.
	tabletEnv := core.Environment{OS: core.OSIOS, Idiom: core.IdiomTablet, SafeArea: core.Edges{Top: 24, Bottom: 20, Left: 16}}
	tabletApp := startLocalTabletWorkspace(t, tabletEnv)
	if tabletApp.Exists("id:native-sidebar-resizer") {
		t.Fatal("touch tablet sidebar should not mount a pointer resizer")
	}
}

//go:build !js

package main

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/vaayne/dex/apps/native/internal/webview"
)

func TestUnifiedShellKeepsWebSurfaceAliveAcrossNativeAndSurfaceRoutes(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("headless unified shell navigation contract")
	}

	app := nsgotest.Start(t, func(_ *core.Scope) core.Node {
		return unifiedShell(unifiedShellConfig{})
	},
		nsgotest.Size(1280, 800),
		nsgotest.Environment(core.Environment{OS: core.OSWeb, Idiom: core.IdiomDesktop}),
	)

	surface := app.WaitFor("id:keep-alive-web-surface", 5*time.Second)
	initialID := surface.ID
	app.WaitFor("id:right-sessions-rail", 5*time.Second)

	// Switching to /board keeps the Web Surface visible and hides the right sessions rail.
	app.Press("id:sidebar-board")
	app.WaitForGone("id:right-sessions-rail", 5*time.Second)
	if app.Exists("id:header-chat") {
		t.Fatal("extraneous Chat button must not appear on non-Chat routes")
	}

	// Switching to native Settings hides the Web Surface without unmounting it.
	app.Press("id:sidebar-settings")
	app.WaitFor("id:settings-general-page", 5*time.Second)
	app.WaitFor("id:settings-tab-bar", 5*time.Second)

	// Clicking native Settings subpage tabs switches inside the NSGo Settings shell.
	app.Press("id:settings-tab-providers")
	app.WaitFor("id:settings-providers-page", 5*time.Second)

	// Returning to a Web Surface route keeps the exact same node ID mounted.
	app.Press("id:sidebar-board")
	app.WaitFor("id:keep-alive-web-surface", 5*time.Second)
	after := app.FindMounted("id:keep-alive-web-surface")
	if after == nil || after.ID != initialID {
		t.Fatalf("keep-alive web surface remounted: before=%v after=%v", initialID, after)
	}
}

func TestUnifiedShellMobileFourTabIAAndSingleSurface(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("headless mobile 4-tab contract")
	}

	app := nsgotest.Start(t, func(_ *core.Scope) core.Node {
		return unifiedShell(unifiedShellConfig{})
	},
		nsgotest.Size(390, 844),
		nsgotest.Environment(core.Environment{OS: core.OSWeb, Idiom: core.IdiomPhone}),
	)

	app.WaitFor("id:dex-mobile-shell", 5*time.Second)
	app.WaitFor("id:mobile-tab-shell", 5*time.Second)
	app.WaitFor("id:mobile-bots-page", 5*time.Second)
	if app.Exists("id:dex-desktop-shell") || app.Exists("id:right-sessions-rail") {
		t.Fatal("compact web viewport should render mobile shell, not desktop 3-column shell")
	}

	initialSurface := app.FindMounted("id:keep-alive-web-surface")
	if initialSurface == nil {
		t.Fatal("keep-alive web surface should be mounted once on mobile")
	}

	// Board tab shows Web Surface without remounting.
	app.Press("id:tab-board")
	boardSurface := app.WaitFor("id:keep-alive-web-surface", 5*time.Second)
	if boardSurface.ID != initialSurface.ID {
		t.Fatalf("surface remounted on Board tab: before=%d after=%d", initialSurface.ID, boardSurface.ID)
	}

	// Integrations tab reuses the exact same Web Surface instance.
	app.Press("id:tab-integrations")
	intSurface := app.WaitFor("id:keep-alive-web-surface", 5*time.Second)
	if intSurface.ID != initialSurface.ID {
		t.Fatalf("surface remounted on Integrations tab: before=%d after=%d", initialSurface.ID, intSurface.ID)
	}

	// Settings tab opens native Settings index, then General hides bottom tab bar and shows Back.
	app.Press("id:tab-settings")
	app.WaitFor("id:settings-index-page", 5*time.Second)
	app.Press("id:settings-index-general")
	app.WaitFor("id:settings-general-page", 5*time.Second)
	app.WaitFor("id:mobile-secondary-header", 5*time.Second)

	// Returning via Back restores Settings index and bottom tab bar.
	app.Press("id:mobile-header-back")
	app.WaitFor("id:settings-index-page", 5*time.Second)
}

func TestUnifiedShellMobileIOSRendersNativeTabBar(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("headless iOS mobile tab shell contract")
	}

	app := nsgotest.Start(t, func(_ *core.Scope) core.Node {
		return unifiedShell(unifiedShellConfig{})
	},
		nsgotest.Size(390, 844),
		nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone}),
	)

	app.WaitFor("id:mobile-tab-shell", 5*time.Second)
	app.WaitFor("id:mobile-bots-page", 5*time.Second)
	if app.FindMounted("id:tab-bar") == nil {
		t.Fatal("expected native mobile.TabBar (id:tab-bar) to be mounted on iOS")
	}
}

func TestUnifiedShellWebNarrowDesktopYieldsRightRail(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("headless narrow desktop viewport contract")
	}

	app := nsgotest.Start(t, func(_ *core.Scope) core.Node {
		return unifiedShell(unifiedShellConfig{})
	},
		nsgotest.Size(900, 800),
		nsgotest.Environment(core.Environment{OS: core.OSWeb, Idiom: core.IdiomDesktop}),
	)

	app.WaitFor("id:dex-desktop-shell", 5*time.Second)
	if app.Exists("id:right-sessions-rail") {
		t.Fatal("right sessions rail should yield below 1024pt width")
	}
	app.Press("id:toggle-right-rail")
	app.WaitFor("id:mobile-sessions-sheet", 5*time.Second)
}

func startMacSurfaceRemoteWorkspace(t *testing.T, withManifest bool) *nsgotest.App {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /api/bots", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"bots":[{"id":"default","name":"Dex"}]}`))
	})
	mux.HandleFunc("GET /api/bots/default", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"default","name":"Dex","provider":"","modelId":"","fallbackProvider":"","fallbackModelId":"","thinkingLevel":"","instructions":"","workdir":{"runnerId":"","path":""}}`))
	})
	mux.HandleFunc("GET /api/settings", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"apis":{},"builtins":[],"providerGroups":[],"providers":[],"quietHours":{"start":"","end":""}}`))
	})
	mux.HandleFunc("GET /api/models", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[]}`))
	})
	mux.HandleFunc("GET /api/tasks", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tasks":[]}`))
	})
	mux.HandleFunc("GET /api/board/attention", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"automations":[],"recent":[],"results":[],"sessions":[]}`))
	})
	mux.HandleFunc("GET /api/events/held", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"events":[],"total":0}`))
	})
	if withManifest {
		mux.HandleFunc("GET /transcript/manifest.json", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"transcript-embed.html":{"file":"assets/transcript-embed-test.js"}}`))
		})
	} else {
		// Simulate an older remote server returning SPA HTML fallback instead of JSON manifest.
		mux.HandleFunc("GET /transcript/manifest.json", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<!doctype html><html></html>`))
		})
	}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		if err := cx.Storage().SetItem(savedOriginKey, server.URL); err != nil {
			t.Fatal(err)
		}
		return root(cx)
	})
	app.WaitFor("id:workspace-shell", 15*time.Second)
	return app
}

func TestNativeCutoverUsesUnifiedShellAndClosesTailRemoteOnNativeRoute(t *testing.T) {
	t.Parallel()
	app := startMacSurfaceRemoteWorkspace(t, true)
	app.WaitFor("id:dex-desktop-shell", 10*time.Second)
	assertMacTitleBarHeight(t, app, 48)
	if app.Exists("id:mac-titlebar-drag-top") {
		t.Fatal("unified macOS shell should let SidebarShell own titlebar drag instead of manual overlay")
	}

	canvas := app.FindMounted(workspaceView)
	var config webview.Config
	if raw, ok := canvas.NativeProps["config"].(string); !ok || json.Unmarshal([]byte(raw), &config) != nil || config.InitialPath != nativeSurfaceInitialPath {
		t.Fatalf("unified WebView config = %+v, want %q", canvas.NativeProps, nativeSurfaceInitialPath)
	}
	surfaceReady(app)

	// botMeta from DexWorkspaceWebView surfaces the Task Key pill in the native header.
	app.Emit(workspaceView, "hostMessage", `{"op":"botMeta","botId":"default","isChat":true,"taskKey":"T-42","desktopAvailable":true,"desktopRunnerName":"Local"}`)
	app.WaitFor("id:header-task-key-pill", 5*time.Second)

	// macOS menu Open Board routes /board into the keep-alive Web Surface.
	app.ChooseMenu("File", "Open Board")
	app.WaitUntil(10*time.Second, func() bool {
		return webCommand(app, "dex-native-navigate", `"/board"`)
	})

	// Navigating from Web Surface to native Settings closes any open TailRemote sub-WebView.
	app.ChooseMenu("Dex", "Settings…")
	app.WaitFor("id:settings-general-page", 10*time.Second)
	app.WaitFor("id:settings-theme-dark", 10*time.Second)
	closedTailRemote := false
	for _, cmd := range app.FindMounted(workspaceView).NativeCommands {
		if cmd.Name == "closeTailRemote" {
			closedTailRemote = true
			break
		}
	}
	if !closedTailRemote {
		t.Fatal("navigating away from Web Surface to native Settings did not emit closeTailRemote")
	}

	// macOS View -> Search opens the native global switcher dialog.
	app.ChooseMenu("View", "Search…")
	app.WaitFor("id:command-dialog", 10*time.Second)
}

func TestNativeOlderRemoteServerFallsBackToThinDexShell(t *testing.T) {
	t.Parallel()
	app := startMacSurfaceRemoteWorkspace(t, false)
	if app.Exists("id:dex-desktop-shell") {
		t.Fatal("older remote server without transcript manifest should fall back to legacy thinWebView")
	}
	assertMacTitleBar(t, app)
	canvas := app.FindMounted(workspaceView)
	var config webview.Config
	if raw, ok := canvas.NativeProps["config"].(string); !ok || json.Unmarshal([]byte(raw), &config) != nil || config.InitialPath != "/" {
		t.Fatalf("legacy fallback WebView config = %+v, want InitialPath /", canvas.NativeProps)
	}
	thinReady(app)
	if !webCommand(app, "dex-native-oauth", "true") {
		t.Fatal("legacy fallback thinWebView did not complete DexShell/2 handshake")
	}
}

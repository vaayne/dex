//go:build !js

package main

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestUnifiedShellKeepsWebSurfaceAliveAcrossNativeAndSurfaceRoutes(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("headless unified shell navigation contract")
	}

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return unifiedShell(cx, nil)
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

	// Clicking a Settings subpage tab returns to the Web Surface with the exact same node ID.
	app.Press("id:settings-tab-providers")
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

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return unifiedShell(cx, nil)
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

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return unifiedShell(cx, nil)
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

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return unifiedShell(cx, nil)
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

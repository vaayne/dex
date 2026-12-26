//go:build !js

package main

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestUnifiedShellKeepsWebSurfaceAliveAcrossNativeRoutes(t *testing.T) {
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

	app.Press("id:sidebar-board")
	app.WaitFor("id:board-refresh", 5*time.Second)
	if app.Exists("id:right-sessions-rail") {
		t.Fatal("right sessions rail should hide on Board")
	}

	app.Press("id:sidebar-settings")
	app.WaitFor("id:settings-theme-dark", 5*time.Second)

	app.Press("id:header-chat")
	app.WaitFor("id:right-sessions-rail", 5*time.Second)
	after := app.FindMounted("id:keep-alive-web-surface")
	if after == nil || after.ID != initialID {
		t.Fatalf("keep-alive web surface remounted: before=%v after=%v", initialID, after)
	}
}

func TestUnifiedShellMobileRendersTabShell(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("headless mobile tab shell contract")
	}

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return unifiedShell(cx, nil)
	},
		nsgotest.Size(390, 844),
		nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone}),
	)

	app.WaitFor("id:mobile-tab-shell", 5*time.Second)
	app.WaitFor("id:keep-alive-web-surface", 5*time.Second)
}

func TestUnifiedShellWebCompactViewportUsesMobileLayout(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("headless compact web viewport contract")
	}

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return unifiedShell(cx, nil)
	},
		nsgotest.Size(390, 844),
		nsgotest.Environment(core.Environment{OS: core.OSWeb, Idiom: core.IdiomPhone}),
	)

	app.WaitFor("id:dex-mobile-shell", 5*time.Second)
	app.WaitFor("id:mobile-tab-shell", 5*time.Second)
	app.WaitFor("id:keep-alive-web-surface", 5*time.Second)
	if app.Exists("id:dex-desktop-shell") || app.Exists("id:right-sessions-rail") {
		t.Fatal("compact web viewport should render mobile shell, not desktop 3-column shell")
	}

	app.Press("id:tab-board")
	app.WaitFor("id:board-refresh", 5*time.Second)

	app.Press("id:tab-settings")
	app.WaitFor("id:settings-theme-dark", 5*time.Second)

	app.Press("id:tab-chat")
	app.WaitFor("id:mobile-open-sessions", 5*time.Second)
	app.Press("id:mobile-open-sessions")
	app.WaitFor("id:mobile-sessions-sheet", 5*time.Second)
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

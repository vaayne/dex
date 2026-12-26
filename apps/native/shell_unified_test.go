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

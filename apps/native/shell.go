//go:build !js

package main

import (
	"context"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/updater"
	"github.com/vaayne/dex/apps/native/settings"
)

func hotKeyStateName(state desktop.HotKeyState) string {
	switch state {
	case desktop.HotKeyRegistered:
		return "registered"
	case desktop.HotKeyTaken:
		return "taken"
	case desktop.HotKeyUnsupported:
		return "unsupported"
	case desktop.HotKeyPending:
		return "pending"
	}
	return "pending"
}

func nativePlatformName(cx *core.Scope) string {
	switch cx.Env().OS() {
	case core.OSMacOS:
		return "macOS"
	case core.OSIOS:
		return "iOS"
	case core.OSAndroid:
		return "Android"
	case core.OSWindows:
		return "Windows"
	case core.OSLinux:
		return "Linux"
	case core.OSWeb:
		return ""
	}
	return ""
}

func readSettingsAppInfo(cx *core.Scope) *settings.AppInfo {
	raw := buildNativeAppInfo(core.App(), updater.Status(cx))
	if raw.Managed == "page" && raw.Store == "" && cx.Env().OS() == core.OSIOS {
		raw.Store = "App Store"
	}
	return &settings.AppInfo{
		Version:   raw.Version,
		Build:     raw.Build,
		Platform:  nativePlatformName(cx),
		Managed:   raw.Managed,
		Store:     raw.Store,
		Available: raw.Available,
		LastCheck: raw.LastCheck,
		Phase:     raw.Phase,
		Progress:  raw.Progress,
	}
}

type workspaceShell struct {
	ctx             context.Context
	client          *workspaceClient
	host            *workspaceHost
	local           *localWorkspace
	desktop         *macDesktopState
	notices         *nativeNotifications
	store           *workspaceStore
	artifactViewer  *artifactViewer
	artifactAction  viewAction
	switcherOpen    *core.Signal[bool]
	switchWorkspace func()
	authExpired     func()
	paneFailed      func()
	appearance      *core.Signal[core.Appearance]
	setAppearance   func(core.Appearance)
	webCanGoBack    *core.Signal[bool]
	unified         bool
	closeTailRemote func()
	surfaceBack     func()
	unifiedCanBack  func() bool
	unifiedBack     func() bool
	sendCommand     func(string)
	sendBack        func()
}

func (s *workspaceShell) workspace(cx *core.Scope) core.Node {
	cx.Effect(func() {
		if s.switcherOpen != nil && s.switcherOpen.Get() {
			s.artifactViewer.close()
			if s.closeTailRemote != nil {
				s.closeTailRemote()
			}
		}
	})
	if s.unified {
		cx.Cleanup(func() {
			if s.host != nil {
				s.host.setNavigator(nil)
			}
			s.unifiedCanBack = nil
			s.unifiedBack = nil
		})
		var desktopProps *settings.DesktopProps
		if s.desktop != nil {
			d := s.desktop
			desktopProps = &settings.DesktopProps{
				LaunchAtLogin:      d.launchAtLogin.Get,
				OnSetLaunchAtLogin: d.setLaunchAtLogin,
				HotKeys: func() []settings.DesktopHotKey {
					return []settings.DesktopHotKey{
						{Action: "show", Shortcut: "⌃⌥⌘D", State: hotKeyStateName(d.showHotKey.State())},
						{Action: "quickAsk", Shortcut: "⌃⌥⌘Space", State: hotKeyStateName(d.quickAskHotKey.State())},
					}
				},
			}
		}
		body := unifiedShell(unifiedShellConfig{
			client:            s.client,
			appearance:        s.appearance,
			setAppearance:     s.setAppearance,
			onSwitchWorkspace: s.switchWorkspace,
			desktopProps:      desktopProps,
			appInfo:           readSettingsAppInfo,
			onCheckAppUpdates: func() {
				if canCheckAppUpdates(cx) {
					updater.Check(cx)
				}
			},
			isLocalWorkspace: s.client != nil && s.client.local != nil,
			surfaceBuilder: func(inner *core.Scope, props webSurfaceProps) core.Node {
				return s.nativeSurfacePane(inner, props)
			},
			onHideSurface: func() {
				if s.closeTailRemote != nil {
					s.closeTailRemote()
				}
			},
			webCanGoBack: s.webCanGoBack.Get,
			onSurfaceBack: func() {
				if s.surfaceBack != nil {
					s.surfaceBack()
				}
			},
			onRegisterHandlers: func(h unifiedShellHandlers) {
				if s.host != nil {
					s.host.setNavigator(h.navigate)
				}
				s.sendCommand = h.command
				s.unifiedCanBack = h.canBack
				s.unifiedBack = h.back
			},
		})
		return core.View{TestID: "workspace-shell", Style: ui.FillRest, Children: []core.Node{
			body,
			s.artifactViewer.dialog(cx),
		}}
	}
	return core.View{TestID: "workspace-shell", Style: ui.FillRest, Children: []core.Node{
		s.thinWebView(cx),
		core.Dynamic(func(cx *core.Scope) core.Node {
			if cx.Env().OS() != core.OSMacOS {
				return nil
			}
			tb := desktop.TitleBar(cx)
			if tb.Top <= 0 {
				return nil
			}
			drag := core.DesktopViewProps{WindowDrag: core.WindowDragOn}
			return core.Group{
				core.View{TestID: "mac-titlebar-drag-top", Desktop: drag, Style: core.Style{
					Position: core.Absolute, Top: core.Pt(0), Left: core.Pt(0), Right: core.Pt(0), Height: core.Pt(8),
				}},
				core.View{TestID: "mac-titlebar-drag-leading", Desktop: drag, Style: core.Style{
					Position: core.Absolute, Top: core.Pt(0), Left: core.Pt(0),
					Width: core.Pt(min(52, max(tb.Left, tb.Right))), Height: core.Pt(tb.Top),
				}},
			}
		}),
		s.artifactViewer.dialog(cx),
	}}
}

func edgeBack(cx *core.Scope, canBack, back func() bool) *core.Responder {
	// Grant resets Delta. Keep the original window coordinate throughout the drag.
	var origin, sign core.Points
	claim := func(e core.ResponderEvent) bool {
		if !canBack() {
			return false
		}
		g := e.Gesture
		origin, sign = g.Origin.X, 1
		edge := origin
		if cx.Env().RTL() {
			edge, sign = cx.Env().Window().Width-origin, -1
		}
		dx, dy := (g.Position.X-origin)*sign, g.Position.Y-g.Origin.Y
		return edge <= 20 && dx > 10 && dx > 2*max(dy, -dy)
	}
	return &core.Responder{Claims: []core.TouchClaim{{OnMove: true, Capture: true, Ask: claim}},
		OnRelease: func(e core.ResponderEvent) {
			if (e.PagePosition.X-origin)*sign > 80 || e.Gesture.Velocity.X*sign > 500 {
				back()
			}
		}}
}

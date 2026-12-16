package main

import (
	"net/url"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
)

// Keep menus as popups. Only dialogs use the sheet form on touch platforms.
type nativeDialog ui.Dialog

func (d nativeDialog) Render(cx *core.Scope) core.Node {
	if os := cx.Env().OS(); os == core.OSIOS || os == core.OSAndroid {
		a := ui.AdaptOf(cx)
		a.Compact = ui.CompactOn
		ui.SetAdapt(cx, a)
	}
	return ui.Dialog(d)
}

// tabParent supplies the remaining parents after the shared breadcrumbs.
func tabParent(r nativeRoute) *nativeRoute {
	switch r.kind {
	case routeChat:
		return new(nativeRoute{kind: routeBots})
	case routeWeb:
		path, query, _ := strings.Cut(r.path(), "?")
		switch {
		case strings.HasPrefix(path, "/settings/") && path != "/settings/general":
			return new(workspaceWebRoute("/settings/general"))
		case r.isArtifacts() || r.isAutomations():
			q, _ := url.ParseQuery(query)
			if bot := q.Get("bot"); notificationSegment(bot) {
				return new(nativeRoute{kind: routeChat, botID: bot})
			}
			return new(nativeRoute{kind: routeBots})
		}
	case routeBots, routeBoard, routeTask, routeSessions, routeSettingsIndex:
	}
	return nil
}

func (s *workspaceShell) tabBar(cx *core.Scope) core.Node {
	// On iOS 26, setting items before the first landscape layout can hide
	// the unselected titles. Let UIKit size the empty bar first.
	window := cx.Env().Window()
	ready := core.NewSignal(cx, cx.Env().OS() != core.OSIOS || window.Width <= window.Height)
	if !ready.GetUntracked() {
		cx.RequestAnimationFrame(func(time.Time) { ready.Set(true) })
	}
	roots := [...]nativeRoute{{kind: routeBots}, {kind: routeBoard}, workspaceWebRoute("/integrations"), workspaceWebRoute("/settings/general")}
	return mobile.TabBar{TestID: "tab-bar", Selected: func() int { return routeTab(s.activeRoute()) }, OnChange: func(i int) {
		if i == 0 && s.activeRoute().kind == routeBots {
			s.botsScroll.ScrollTo(core.Point{}, true)
			return
		}
		if i >= 0 && i < len(roots) {
			s.open(roots[i])
		}
	}, ItemsFunc: func() []mobile.TabBarItem {
		if !ready.Get() {
			return nil
		}
		return []mobile.TabBarItem{
			{Title: locales.TabBots(cx), SVG: botsTabIcon},
			{Title: locales.TabBoard(cx), SVG: boardTabIcon, Badge: mobile.TabBadge{Text: attentionBadge(s.store.attentionCount())}},
			{Title: locales.TabIntegrations(cx), SVG: integrationsTabIcon},
			{Title: locales.TabSettings(cx), SVG: settingsTabIcon},
		}
	}, Style: core.Style{FlexShrink: core.NoShrink}}
}

func (s *workspaceShell) edgeBack(cx *core.Scope, offset *core.Signal[core.Points], back func() bool) *core.Responder {
	// Grant resets Delta. Keep the original window coordinate throughout the drag.
	var origin, sign core.Points
	claim := func(e core.ResponderEvent) bool {
		if !s.showBack() {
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
	move := func(e core.ResponderEvent) { offset.Set(sign * max(0, (e.PagePosition.X-origin)*sign)) }
	return &core.Responder{Claims: []core.TouchClaim{{OnMove: true, Capture: true, Ask: claim}}, OnGrant: move, OnMove: move,
		OnRelease: func(e core.ResponderEvent) {
			if (e.PagePosition.X-origin)*sign > 80 || e.Gesture.Velocity.X*sign > 500 {
				back()
			}
			offset.Set(0)
		}, OnTerminate: func(core.ResponderEvent) { offset.Set(0) }}
}

var (
	botsTabIcon         = core.MustParseSVG([]byte(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 8V4H8"/><rect width="16" height="12" x="4" y="8" rx="2"/><path d="M2 14h2"/><path d="M20 14h2"/><path d="M15 13v2"/><path d="M9 13v2"/></svg>`))
	boardTabIcon        = core.MustParseSVG([]byte(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M13 5h8"/><path d="M13 12h8"/><path d="M13 19h8"/><path d="m3 17 2 2 4-4"/><rect x="3" y="4" width="6" height="6" rx="1"/></svg>`))
	integrationsTabIcon = core.MustParseSVG([]byte(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M17 19a1 1 0 0 1-1-1v-2a2 2 0 0 1 2-2h2a2 2 0 0 1 2 2v2a1 1 0 0 1-1 1z"/><path d="M17 21v-2"/><path d="M19 14V6.5a1 1 0 0 0-7 0v11a1 1 0 0 1-7 0V10"/><path d="M21 21v-2"/><path d="M3 5V3"/><path d="M4 10a2 2 0 0 1-2-2V6a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2a2 2 0 0 1-2 2z"/><path d="M7 5V3"/></svg>`))
	settingsTabIcon     = core.MustParseSVG([]byte(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831 2.34 2.34 0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 2.34 2.34 0 0 0-3.32-1.915 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915"/><circle cx="12" cy="12" r="3"/></svg>`))
)

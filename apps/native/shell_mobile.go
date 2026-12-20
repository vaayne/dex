package main

import (
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/ui"
)

// Keep menus as popups. Only dialogs use the sheet form on touch platforms.
type nativeDialog ui.Dialog

func (d nativeDialog) Render(cx *core.Scope) core.Node {
	if touchPlatform(cx) {
		a := ui.AdaptOf(cx)
		a.Compact = ui.CompactOn
		ui.SetAdapt(cx, a)
	}
	return ui.Dialog(d)
}

// tabParent supplies the remaining parents after the shared breadcrumbs.
func tabParent(r, listParent nativeRoute) *nativeRoute {
	switch r.kind {
	case routeChat:
		return new(nativeRoute{kind: routeBots})
	case routeWeb:
		path, _, _ := strings.Cut(r.path(), "?")
		switch {
		case strings.HasPrefix(path, "/settings/"):
			return new(workspaceWebRoute("/settings"))
		case r.isArtifacts() || r.isAutomations():
			return &listParent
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
	roots := func() []navigationItem {
		var result []navigationItem
		for _, item := range s.store.model().Items {
			if item.ID != "sessions" {
				result = append(result, item)
			}
		}
		return result
	}
	return mobile.TabBar{TestID: "tab-bar", Selected: func() int {
		current := navigationItems[routeTab(s.activeRoute())]
		for i, item := range roots() {
			if item.ID == current {
				return i
			}
		}
		return 0
	}, OnChange: func(i int) {
		items := roots()
		if i < 0 || i >= len(items) {
			return
		}
		id := items[i].ID
		if id == "bots" && s.activeRoute().kind == routeBots {
			s.botsScroll.ScrollTo(core.Point{}, true)
			return
		}
		s.selectAction(id)
	}, ItemsFunc: func() []mobile.TabBarItem {
		if !ready.Get() {
			return nil
		}
		icons := map[string]*core.SVG{"bots": botsTabIcon, "board": boardTabIcon, "integrations": integrationsTabIcon, "settings": settingsTabIcon}
		var items []mobile.TabBarItem
		for _, item := range roots() {
			items = append(items, mobile.TabBarItem{Title: rootLabel(cx, item.ID), SVG: icons[item.ID], Badge: mobile.TabBadge{Text: attentionBadge(item.Badge)}})
		}
		return items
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

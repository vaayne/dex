package main

import (
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
)

func attentionBadge(count int) string {
	if count > 99 {
		return "99+"
	}
	if count > 0 {
		return strconv.Itoa(count)
	}
	return ""
}

func routeTab(r nativeRoute) int {
	switch r.kind {
	case routeBoard, routeTask:
		return 1
	case routeSettingsIndex:
		return 3
	case routeBots, routeChat, routeSessions:
		return 0
	case routeWeb:
		path, _, _ := strings.Cut(r.path(), "?")
		switch {
		case path == "/integrations":
			return 2
		case strings.HasPrefix(path, "/settings/"):
			return 3
		case strings.HasPrefix(path, "/board/"):
			return 1
		}
	}
	return 0
}

func mobileParent(r, sessionParent, artifactsParent nativeRoute) *nativeRoute {
	switch r.kind {
	case routeChat:
		if r.sessionID > 0 {
			return new(nativeRoute{kind: routeChat, botID: r.botID})
		}
		return new(nativeRoute{kind: routeBots})
	case routeSessions:
		if sessionParent.kind == routeChat && sessionParent.botID == r.botID {
			return &sessionParent
		}
		return new(nativeRoute{kind: routeChat, botID: r.botID})
	case routeTask:
		return new(nativeRoute{kind: routeBoard})
	case routeWeb:
		path := r.path()
		switch {
		case strings.HasPrefix(path, "/settings/"):
			return new(nativeRoute{kind: routeSettingsIndex})
		case strings.HasPrefix(path, "/board/"):
			return new(nativeRoute{kind: routeBoard})
		case strings.HasPrefix(path, "/b/"):
			if bot, section, detail, ok := botSubpage(path); ok {
				if section == "artifacts" && artifactsParent.kind == routeChat && artifactsParent.botID == bot {
					return &artifactsParent
				}
				if section == "integrations" || section == "secrets" || (section == "channels" && detail != "") {
					return new(workspaceWebRoute("/b/" + bot + "/bot"))
				}
				if section == "automations" && detail != "" {
					return new(workspaceWebRoute("/b/" + bot + "/automations"))
				}
				return new(nativeRoute{kind: routeChat, botID: bot})
			}
			bot, _, _ := strings.Cut(strings.TrimPrefix(path, "/b/"), "/")
			return new(nativeRoute{kind: routeChat, botID: bot})
		}
	case routeBots, routeBoard, routeSettingsIndex:
	}
	return nil
}

func (s *workspaceShell) mobile(cx *core.Scope, bindBack func(func() bool)) core.Node {
	current := core.NewSignal(cx, nativeRoute{kind: routeBots})
	active := current.Get
	var sessionParent, artifactsParent nativeRoute
	s.activeRoute, s.syncWebRoute = active, current.Set
	s.open = func(next nativeRoute) {
		previous := current.GetUntracked()
		if next == previous {
			return
		}
		if next.kind == routeSessions {
			sessionParent = previous
		}
		if next.kind == routeWeb {
			if _, section, _, ok := botSubpage(next.path()); ok && section == "artifacts" && previous.kind == routeChat {
				artifactsParent = previous
			}
		}
		current.Set(next)
	}
	parent := func() *nativeRoute { return mobileParent(active(), sessionParent, artifactsParent) }
	activeOverlay := func() bool { return active().isWeb() && s.webOverlayOpen.Get() }
	s.showTabBar = func() bool {
		return parent() == nil && !activeOverlay() && !s.search.Get() && !s.createBot.Get() && (s.switcherOpen == nil || !s.switcherOpen.Get()) && cx.Env().KeyboardHeight() == 0
	}
	back := func() bool {
		switch {
		case s.switcherOpen != nil && s.switcherOpen.Get():
			s.switcherOpen.Set(false)
		case s.createBot.Get():
			s.createBot.Set(false)
		case s.search.Get():
			s.search.Set(false)
		case activeOverlay():
			s.host.send("dex-native-back", true)
		default:
			if r := parent(); r != nil {
				s.open(*r)
			} else {
				return false
			}
		}
		return true
	}
	bindBack(back)
	roots := [...]nativeRoute{{kind: routeBots}, {kind: routeBoard}, workspaceWebRoute("/integrations"), {kind: routeSettingsIndex}}
	bar := mobile.TabBar{TestID: "tab-bar", Selected: func() int { return routeTab(active()) }, OnChange: func(i int) {
		if i >= 0 && i < len(roots) {
			s.open(roots[i])
		}
	}, ItemsFunc: func() []mobile.TabBarItem {
		return []mobile.TabBarItem{
			{Title: locales.TabBots(cx), SVG: botsTabIcon},
			{Title: locales.TabBoard(cx), SVG: boardTabIcon, Badge: mobile.TabBadge{Text: attentionBadge(s.store.attentionCount())}},
			{Title: locales.TabIntegrations(cx), SVG: integrationsTabIcon},
			{Title: locales.TabSettings(cx), SVG: settingsTabIcon},
		}
	}, Style: core.Style{FlexShrink: core.NoShrink}}
	return core.View{TestID: "mobile-shell", Style: ui.FillRest, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, MinHeight: core.Pt(44),
			Padding: core.Symmetric(0, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink},
			StyleFunc: func() core.Style { return core.Style{BorderColor: cx.Palette().Border} }, Children: []core.Node{
				core.Show{When: func() bool { return parent() != nil || activeOverlay() }, Then: func(cx *core.Scope) core.Node {
					return ui.IconButton{Icon: lucide.ChevronLeft, Label: locales.Back(cx), Size: 40, OnPress: func() { back() }}
				}},
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						r := active()
						return s.chatHeading(cx, r, func() string { return s.title(cx, r) })
					}),
				}},
				core.Dynamic(func(cx *core.Scope) core.Node {
					r := active()
					var actions []core.Node
					if r.kind == routeChat {
						actions = s.chatActions(cx, r, false)
					} else if parent() == nil {
						wsIcon := lucide.Globe
						if s.client.local != nil {
							wsIcon = lucide.Laptop
						}
						actions = []core.Node{
							ui.IconButton{Icon: wsIcon, Label: locales.SwitchWorkspace(cx), TestID: "mobile-workspace-switcher", Size: 32, IconSize: 16, OnPress: s.switchWorkspace},
							ui.IconButton{Icon: lucide.Search, Label: locales.Search(cx), Size: 32, IconSize: 16, OnPress: func() { s.search.Set(true) }},
						}
						if r.kind == routeBots {
							actions = append(actions, ui.IconButton{Icon: lucide.Plus, Label: locales.CreateBot(cx), TestID: "create-bot", Size: 32, IconSize: 16, OnPress: func() { s.createBot.Set(true) }})
						}
					}
					return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 2, FlexShrink: core.NoShrink}, Children: actions}
				}),
			}},
		s.routePane(active),
		core.Show{When: s.showTabBar, Then: func(*core.Scope) core.Node { return bar }},
		s.commandDialog(cx), s.createBotDialog(cx),
	}}
}

package main

import (
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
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
		path := r.webPath
		switch {
		case path == "/integrations" || strings.HasPrefix(path, "/integrations?"):
			return 2
		case strings.HasPrefix(path, "/settings/"):
			return 3
		case strings.HasPrefix(path, "/board/"):
			return 1
		}
	}
	return 0
}

func (s *workspaceShell) mobile(cx *core.Scope, bindBack func(func() bool)) core.Node {
	selected := core.NewSignal(cx, 0)
	roots := []nativeRoute{{kind: routeBots}, {kind: routeBoard}, workspaceWebRoute("/integrations"), {kind: routeSettingsIndex}}
	names := []func(*core.Scope) string{locales.TabBots, locales.TabBoard, locales.TabIntegrations, locales.TabSettings}
	icons := []*core.SVG{botsTabIcon, boardTabIcon, integrationsTabIcon, settingsTabIcon}
	ids := []string{"tab-bots", "tab-board", "tab-integrations", "tab-settings"}
	var navs []*base.Nav[nativeRoute]
	var destinations []*core.Signal[nativeRoute]
	for _, r := range roots {
		navs = append(navs, base.NewNav(cx, r))
		destinations = append(destinations, core.NewSignal(cx, r))
	}
	current := func(i int) nativeRoute { rs := navs[i].Routes(); return rs[len(rs)-1] }
	s.activeRoute = func() nativeRoute { return current(selected.Get()) }
	s.open = func(r nativeRoute) {
		if r != s.activeRoute() {
			s.artifactsBot.Set("")
		}
		s.selectWeb(r)
		index := routeTab(r)
		// Keep the visible pane for consecutive Web routes. A tab change still
		// destroys that tab's WebView before the next pane is used.
		if r.isWeb() && current(selected.GetUntracked()).isWeb() {
			index = selected.GetUntracked()
		}
		nav := navs[index]
		if r.isWeb() {
			destinations[index].Set(r)
		}
		switch {
		case r == roots[index]:
			nav.PopToRoot()
			if current(index) != r {
				nav.Replace(r)
			}
		case r.isWeb() && current(index).isWeb():
		case r == current(index):
		case !r.isWeb() && slices.Contains(nav.Routes(), r):
			nav.Pop(nav.Depth() - slices.Index(nav.Routes(), r))
		default:
			if current(index).isWeb() {
				nav.Pop(1)
			}
			if r.kind == routeBoard {
				nav.PopToRoot()
				nav.Replace(r)
			} else {
				nav.Push(r)
			}
		}
		selected.Set(index)
	}
	back := func() bool {
		if s.artifactsBot.Get() != "" {
			s.artifactsBot.Set("")
			return true
		}
		if s.createBot.Get() {
			s.createBot.Set(false)
			return true
		}
		if s.search.Get() {
			s.search.Set(false)
			return true
		}
		n := navs[selected.GetUntracked()]
		if n.Depth() > 0 {
			n.Pop(1)
			return true
		}
		return false
	}
	bindBack(back)
	tabs := make([]ui.ShellTab, len(roots))
	for i := range tabs {
		n := navs[i]
		tabs[i] = ui.ShellTab{TextFunc: func() string { return names[i](cx) }, Icon: func() *core.SVG { return icons[i] }, TestID: ids[i],
			Content: func(_ *core.Scope) core.Node {
				return n.Stack(ui.FillRest, func(page *core.Scope, r nativeRoute, depth func() int) base.NavPage {
					var trailing core.Node
					if r.kind == routeChat {
						trailing = core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter}, Children: s.chatActions(page, r.botID, true)}
					} else if depth() == 0 {
						items := []core.Node{ui.Button{Icon: lucide.Search, Label: locales.Search(page), Variant: ui.ButtonGhost, OnPress: func() { s.search.Set(true) }}}
						if r.kind == routeBots {
							items = append(items, s.createBotButton(page))
						}
						trailing = core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter}, Children: items}
					}
					var content core.Node
					if r.isWeb() {
						content = s.routePane(destinations[i].Get, func() bool { return selected.Get() == i && depth() == n.Depth() && current(i).isWeb() })
					} else {
						content = core.Show{When: func() bool { return selected.Get() == i && depth() == n.Depth() }, Then: func(cx *core.Scope) core.Node { return s.page(cx, r) }}
					}
					// Keep the controls and WebView below the native bar. A transparent
					// bar gives scroll views a native top inset and overlays fixed content.
					title := func() string {
						if r.isWeb() {
							return s.title(page, destinations[i].Get())
						}
						name := s.title(page, r)
						if r.kind == routeChat && selected.Get() == i && depth() == n.Depth() {
							if session := s.chatSessionName.Get(); session != "" {
								return name + " · " + session
							}
						}
						return name
					}
					screen := base.NavPage{
						TitleFunc: title, HeaderBackTitle: locales.Back(page), HeaderRight: trailing,
						HeaderStyleFunc: func() core.Style {
							colors := ui.ColorsOf(page)
							return core.Style{Background: colors.Background(), Color: colors.Text(), TintColor: colors.Text()}
						},
						StyleFunc: func() core.Style { return core.Style{Background: ui.ColorsOf(page).Background()} },
						Children:  []core.Node{content},
					}
					if page.Env().OS() == core.OSIOS {
						// A titled NSGo screen is one accessibility element in UIKit.
						// Put the title in the bar so it does not hide the WebKit subtree.
						screen.TitleFunc = nil
						screen.HeaderTitle = core.Text{ContentFunc: title, Role: core.RoleHeader, MaxLines: 1,
							Style: ui.TypeTitle.Merge(core.Style{FontSize: 17}), StyleFunc: ui.Colored(ui.ColorsOf(page).Text)}
					}
					if r.kind == routeChat {
						screen.HeaderTitle = core.Dynamic(func(cx *core.Scope) core.Node { return s.chatHeading(cx, r, title) })
					}
					return screen
				})
			},
		}
		if i == 1 {
			tabs[i].Badge = func() mobile.TabBadge { return mobile.TabBadge{Text: attentionBadge(s.store.attentionCount())} }
		}
	}
	return core.View{Style: ui.FillRest, Children: []core.Node{
		ui.TabShell{TestID: "mobile-shell", Tabs: tabs, Selected: selected.Get, OnChange: func(i int) {
			s.artifactsBot.Set("")
			selected.Set(i)
		}, BarHidden: func() bool {
			return navs[selected.Get()].Depth() > 0 || s.search.Get() || s.createBot.Get() || cx.Env().KeyboardHeight() > 0
		}}, s.commandDialog(cx), s.createBotDialog(cx), s.artifactDialog(),
	}}
}

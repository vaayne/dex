package main

import (
	"cmp"
	"math"
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
)

const sidebarOpenKey = "dex.sidebar.open"
const sidebarWidthKey = "dex.sidebar.width"

func (s *workspaceShell) desktop(cx *core.Scope, bindToggle func(func())) core.Node {
	storage := cx.Storage()
	savedOpen, _ := storage.GetItem(sidebarOpenKey)
	savedWidth, _ := storage.GetItem(sidebarWidthKey)
	value, err := strconv.ParseFloat(savedWidth, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		value = 240
	}
	width := core.NewSignal(cx, core.Points(max(180, min(360, value))))
	open := core.NewSignal(cx, savedOpen != "false")
	setOpen := func(next bool) { open.Set(next); _ = storage.SetItem(sidebarOpenKey, strconv.FormatBool(next)) }
	bindToggle(func() { setOpen(!open.GetUntracked()) })
	route := core.NewSignal(cx, nativeRoute{kind: routeChat})
	active := core.NewMemo(cx, func() nativeRoute {
		r := route.Get()
		if r.kind == routeChat && r.botID == "" {
			r.botID = s.defaultBot()
		}
		return r
	}).Get
	s.activeRoute = active
	sessionOpen := core.NewSignal(cx, false)
	sessionBot := core.NewSignal(cx, "")
	s.open = func(next nativeRoute) {
		s.selectWeb(next)
		if next.kind == routeSessions {
			sessionBot.Set(next.botID)
			sessionOpen.Set(true)
			return
		}
		sessionOpen.Set(false)
		if next != active() {
			route.Set(next)
		}
	}
	cx.OnKey("mod+k", func() { s.search.Set(true) })
	side := ui.Sidebar{TestID: "desktop-sidebar", Selected: func() string {
		r := active()
		if r.kind == routeChat || r.kind == routeSessions {
			return "/b/" + r.botID
		}
		return r.path()
	}, OnSelect: func(path string) {
		if next, ok := parseNativeRoute(path); ok {
			s.open(next)
		}
	}, SectionsFunc: func() []ui.SidebarSection {
		bots := ui.SidebarSection{TestID: "sidebar-bots"}
		for _, bot := range s.store.bots.Get() {
			if !notificationSegment(bot.ID) {
				continue
			}
			path := "/b/" + bot.ID
			destinations := []routeLabel{{locales.MainChat, nativeRoute{kind: routeChat, botID: bot.ID}}, {locales.Sessions, nativeRoute{kind: routeSessions, botID: bot.ID}}}
			for i, page := range botWebPages {
				title := []func(*core.Scope) string{locales.BotSettings, locales.TabIntegrations, locales.Channels, locales.Automations, locales.Vault}[i]
				destinations = append(destinations, routeLabel{title, workspaceWebRoute(path + "/" + page)})
			}
			var menu []core.Node
			for _, item := range destinations {
				menu = append(menu, ui.MenuItem{Text: item.label(cx), OnSelect: func() { s.open(item.route) }})
			}
			var dot core.Node
			if status := s.store.botStatus(bot); status != "" {
				dot = core.View{Style: core.Style{Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 4}, StyleFunc: func() core.Style {
					color := ui.ColorsOf(cx).Accent()
					if status == "working" {
						color = core.RGB(0xb45309)
						if cx.Dark() {
							color = core.RGB(0xe0a25a)
						}
					}
					return core.Style{Background: color}
				}}
			}
			name := cmp.Or(bot.Name, bot.ID)
			bots.Items = append(bots.Items, ui.SidebarItem{ID: path, Text: name, Menu: menu, Content: core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexGrow: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
					ui.Icon(lucide.Bot, 16, ui.ColorsOf(cx).Muted), core.Text{Content: name, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)})}, dot,
				},
			}})
		}
		boardBadge := attentionBadge(s.store.attentionCount())
		var badgeNode core.Node
		if boardBadge != "" {
			badgeNode = ui.Badge{Text: boardBadge, Variant: ui.BadgeAccent}
		}
		boardItem := ui.SidebarItem{ID: "/board", Text: locales.TabBoard(cx), Content: core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexGrow: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
				ui.Icon(lucide.ListTodo, 16, ui.ColorsOf(cx).Muted), core.Text{Content: locales.TabBoard(cx), MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)})}, badgeNode,
			},
		}}
		return []ui.SidebarSection{bots, {Title: locales.Workspace(cx), Items: []ui.SidebarItem{
			boardItem, {ID: "/integrations", Text: locales.TabIntegrations(cx), Icon: lucide.Cable}, {ID: "/settings", Text: locales.TabSettings(cx), Icon: lucide.Settings},
		}}}
	}}
	return ui.SidebarShell{Variant: ui.SidebarShellPlain, TestID: "desktop-shell", Open: open.Get, OnOpenChange: setOpen,
		Width: width.Get, OnWidthChange: func(next core.Points) {
			width.Set(next)
			_ = storage.SetItem(sidebarWidthKey, strconv.FormatFloat(float64(next), 'f', -1, 64))
		}, DefaultWidth: 240, MinWidth: 180, MaxWidth: 360,
		Sidebar: []core.Node{core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Padding: core.Symmetric(0, 12)}, Children: []core.Node{
			core.Text{Content: locales.TabBots(cx), Role: core.RoleHeader, Style: ui.TypeCaption.Merge(core.Style{FlexGrow: 1}), StyleFunc: ui.Colored(ui.ColorsOf(cx).Muted)}, s.createBotButton(cx),
		}}, side}, SidebarActions: []core.Node{
			ui.SidebarButton{Text: locales.Search(cx), Icon: lucide.Search, Shortcut: "mod+k", OnPress: func() { s.search.Set(true) }},
		}, SidebarFooter: []core.Node{core.Text{Content: s.workspaceLabel(cx, false), Style: ui.TypeCaption, MaxLines: 1}, ui.SidebarButton{Text: locales.SwitchWorkspace(cx), OnPress: s.switchWorkspace}},
		Header: []core.Node{core.Text{ContentFunc: func() string { return s.title(cx, active()) }, Role: core.RoleHeader, Style: ui.TypeTitle}},
		Content: []core.Node{s.routePane(active, func() bool { return true }), s.commandDialog(cx), s.createBotDialog(cx),
			core.Show{When: sessionOpen.Get, Then: func(cx *core.Scope) core.Node {
				return viewDialog(cx, locales.Sessions(cx), sessionOpen, nil, []core.Node{core.View{Style: core.Style{Height: core.Pt(370)}, Children: []core.Node{s.sessions(cx, sessionBot.Get())}}}, nil)
			}},
		},
	}
}

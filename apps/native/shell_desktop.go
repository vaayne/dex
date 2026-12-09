package main

import (
	"cmp"
	"math"
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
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
	s.activeRoute, s.syncWebRoute = active, route.Set
	sessionOpen := core.NewSignal(cx, false)
	sessionBot := core.NewSignal(cx, "")
	s.open = func(next nativeRoute) {
		if next.kind == routeSessions {
			sessionBot.Set(next.botID)
			sessionOpen.Set(true)
			return
		}
		sessionOpen.Set(false)
		if next != active() {
			s.artifactsBot.Set("")
			route.Set(next)
		}
	}
	cx.OnKey("mod+k", func() { s.search.Set(true) })
	side := ui.Sidebar{TestID: "desktop-sidebar", Selected: func() string {
		r := active()
		if r.kind == routeChat || r.kind == routeSessions {
			return "/b/" + r.botID
		}
		if r.isWeb() && routeTab(r) == 2 {
			return "/integrations"
		}
		return r.path()
	}, OnSelect: func(path string) {
		if next, ok := parseNativeRoute(path); ok {
			s.open(next)
		}
	}, SectionsFunc: func() []ui.SidebarSection {
		bots := ui.SidebarSection{TestID: "sidebar-bots", Title: locales.TabBots(cx), Actions: s.createBotButton(cx)}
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
					p := cx.Palette()
					color := p.Accent
					if status == "working" {
						color = p.Warning
					}
					return core.Style{Background: color}
				}}
			}
			name := cmp.Or(bot.Name, bot.ID)
			bots.Items = append(bots.Items, ui.SidebarItem{ID: path, Text: name, Menu: menu, Content: core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexGrow: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
					botAvatar(bot.ID, name, 20), core.Text{Content: name, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)})}, dot,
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
		integrationsItem := ui.SidebarItem{ID: "/integrations", Text: locales.TabIntegrations(cx), Content: core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexGrow: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
				ui.Icon(lucide.Cable, 16, ui.ColorsOf(cx).Muted), core.Text{Content: locales.TabIntegrations(cx), MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)})},
			},
		}}
		return []ui.SidebarSection{{Items: []ui.SidebarItem{boardItem, integrationsItem}}, bots}
	}}
	searchRow := core.View{
		Style: core.Style{Padding: core.Edges{Left: 10, Right: 10, Bottom: 8}, FlexShrink: core.NoShrink},
		Children: []core.Node{
			ui.SidebarButton{
				TestID:   "sidebar-search",
				Text:     locales.Search(cx),
				Icon:     lucide.Search,
				Shortcut: "mod+k",
				Variant:  ui.SidebarButtonField,
				OnPress:  func() { s.search.Set(true) },
			},
		},
	}
	colors := ui.ColorsOf(cx)
	wsIcon := lucide.Globe
	if s.client.local != nil {
		wsIcon = lucide.Laptop
	}
	footerButtonStyle := func(selected bool) func() core.Style {
		return func() core.Style {
			st := core.Style{
				Hover:        &core.Style{Background: ui.Alpha(colors.Text(), 0.06)},
				FocusVisible: ui.FocusRing(cx, -2),
			}
			if selected {
				st.Selected = &core.Style{Background: ui.Alpha(colors.Text(), 0.1)}
			}
			return st
		}
	}
	workspaceButton := base.Button{
		TestID:  "sidebar-workspace",
		Label:   locales.SwitchWorkspace(cx),
		OnPress: func(core.PressEvent) { s.switchWorkspace() },
		Style: core.Style{
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Gap:          8,
			FlexGrow:     1,
			FlexShrink:   core.Shrink(1),
			MinWidth:     core.Pt(0),
			MinHeight:    core.Pt(32),
			Padding:      core.Symmetric(0, 8),
			CornerRadius: 8,
			Cursor:       core.CursorDefault,
		},
		StyleFunc: footerButtonStyle(false),
		Children: []core.Node{
			ui.Icon(wsIcon, 15, colors.Muted),
			core.Text{
				Content:   s.workspaceLabel(cx, false),
				MaxLines:  1,
				Style:     ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), NumberOfLines: 1, TextOverflow: core.EllipsizeTail}),
				StyleFunc: ui.Colored(colors.Text),
			},
			ui.Icon(lucide.ChevronsUpDown, 14, colors.Muted),
		},
	}
	settingsButton := base.Button{
		TestID:   "sidebar-settings",
		Label:    locales.TabSettings(cx),
		Selected: func() bool { return routeTab(active()) == 3 },
		OnPress:  func(core.PressEvent) { s.open(nativeRoute{kind: routeSettingsIndex}) },
		Style: core.Style{
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			Width:          core.Pt(32),
			Height:         core.Pt(32),
			FlexShrink:     core.NoShrink,
			CornerRadius:   8,
			Cursor:         core.CursorDefault,
		},
		StyleFunc: footerButtonStyle(true),
		Children:  []core.Node{ui.Icon(lucide.Settings, 16, colors.Muted)},
	}
	return ui.SidebarShell{Variant: ui.SidebarShellPlain, TestID: "desktop-shell", Open: open.Get, OnOpenChange: setOpen,
		Width: width.Get, OnWidthChange: func(next core.Points) {
			width.Set(next)
			_ = storage.SetItem(sidebarWidthKey, strconv.FormatFloat(float64(next), 'f', -1, 64))
		}, DefaultWidth: 240, MinWidth: 180, MaxWidth: 360,
		Sidebar: []core.Node{searchRow, side}, SidebarFooter: []core.Node{workspaceButton, settingsButton},
		Header: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			r := active()
			return s.chatHeading(cx, r, func() string { return s.title(cx, r) })
		})},
		Actions: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			r := active()
			if r.kind != routeChat {
				return nil
			}
			return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4}, Children: s.chatActions(cx, r, false)}
		})},
		Content: []core.Node{s.routePane(active), s.commandDialog(cx), s.createBotDialog(cx), s.artifactDialog(),
			core.Show{When: sessionOpen.Get, Then: func(cx *core.Scope) core.Node {
				return viewDialog(cx, locales.Sessions(cx), sessionOpen, nil, []core.Node{core.View{Style: core.Style{Height: core.Pt(370)}, Children: []core.Node{s.sessions(cx, sessionBot.Get())}}}, nil)
			}},
		},
	}
}

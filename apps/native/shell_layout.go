package main

import (
	"cmp"
	"math"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

type layoutTier uint8

const (
	tierMobile layoutTier = iota
	tierPad
	tierDesktop
)

const (
	padMinWidth     core.Points = 640
	desktopMinWidth core.Points = 1024
	wideMinHeight   core.Points = 500
	padRailWidth    core.Points = 56
	sidebarOpenKey              = "dex.sidebar.open"
	sidebarWidthKey             = "dex.sidebar.width"
)

func windowLayoutTier(size core.Size) layoutTier {
	if size.Width <= 0 {
		return tierDesktop
	}
	if size.Height > 0 && size.Height < wideMinHeight {
		return tierMobile
	}
	if size.Width >= desktopMinWidth {
		return tierDesktop
	}
	if size.Width >= padMinWidth {
		return tierPad
	}
	return tierMobile
}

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

func parentRoute(r, sessionParent, artifactsParent nativeRoute) *nativeRoute {
	switch r.kind {
	case routeChat:
		if r.sessionID > 0 {
			return new(nativeRoute{kind: routeChat, botID: r.botID})
		}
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

// sidebarSessionItem is one Session under its Bot. Each state has its own icon and text, as on Web,
// so the row reads without color. An unread result has a bold title. The 28pt inset (20pt avatar
// and 8pt gap) aligns the row with the Bot name.
func sidebarSessionItem(cx *core.Scope, botID string, session api.BoardAttentionSession) ui.SidebarItem {
	id := strconv.FormatInt(session.Id, 10)
	title := cmp.Or(strings.TrimSpace(session.Title), "Session #"+id)
	colors := ui.ColorsOf(cx)
	icon, tint, label := sessionStatus(cx, session)
	unread := session.State == api.BoardAttentionSessionStateDone || session.State == api.BoardAttentionSessionStateFailed
	titleStyle := ui.TypeCaption.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), NumberOfLines: 1, TextOverflow: core.EllipsizeTail})
	titleColor := colors.Muted
	if unread {
		titleStyle, titleColor = titleStyle.Merge(core.Style{FontWeight: ui.Semibold}), colors.Text
	}
	return ui.SidebarItem{ID: "/b/" + botID + "/s/" + id, Text: title + ", " + label, TestID: "sidebar-session-" + id, Content: core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexGrow: 1, MinWidth: core.Pt(0), Padding: core.Edges{Left: 28}},
		Children: []core.Node{
			ui.Icon(icon, 14, tint),
			core.Text{Content: title, MaxLines: 1, Style: titleStyle, StyleFunc: ui.Colored(titleColor)},
			core.Text{Content: label, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{FlexShrink: core.NoShrink}), StyleFunc: ui.Colored(tint)},
		},
	}}
}

// sessionStatus is the icon, tint, and text of a sidebar Session state.
func sessionStatus(cx *core.Scope, session api.BoardAttentionSession) (func() *core.SVG, func() core.Color, string) {
	colors := ui.ColorsOf(cx)
	switch session.State {
	case api.BoardAttentionSessionStateAttention:
		return lucide.MessageCircleQuestionMark, colors.Warn, locales.SessionNeedsYou(cx)
	case api.BoardAttentionSessionStateRunning:
		if boardSessionStalled(session) {
			return lucide.TriangleAlert, colors.Warn, locales.Stalled(cx)
		}
		return lucide.LoaderCircle, colors.Accent, locales.SessionRunning(cx)
	case api.BoardAttentionSessionStateOffline:
		return lucide.Unplug, colors.Muted, locales.SessionOffline(cx)
	case api.BoardAttentionSessionStateDone:
		return lucide.CircleCheck, colors.Up, locales.SessionDone(cx)
	case api.BoardAttentionSessionStateFailed:
		return lucide.CircleX, colors.Danger, locales.SessionFailed(cx)
	case api.BoardAttentionSessionStateQueued:
	}
	return lucide.CircleDashed, colors.Muted, locales.SessionQueued(cx)
}

func (s *workspaceShell) workspace(cx *core.Scope, bindToggle func(func()), bindBack func(func() bool)) core.Node {
	storage := cx.Storage()
	savedOpen, _ := storage.GetItem(sidebarOpenKey)
	savedWidth, _ := storage.GetItem(sidebarWidthKey)
	value, err := strconv.ParseFloat(savedWidth, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		value = 240
	}
	width := core.NewSignal(cx, core.Points(max(180, min(360, value))))
	dockedOpen := core.NewSignal(cx, savedOpen != "false")
	setDockedOpen := func(next bool) { dockedOpen.Set(next); _ = storage.SetItem(sidebarOpenKey, strconv.FormatBool(next)) }
	drawerOpen := core.NewSignal(cx, false)
	tier := core.NewMemo(cx, func() layoutTier { return windowLayoutTier(cx.Env().Window()) }).Get
	cx.Effect(func() {
		if tier() == tierDesktop {
			drawerOpen.Set(false)
		}
	})
	toggle := func() {
		if tier() == tierDesktop {
			setDockedOpen(!dockedOpen.GetUntracked())
			return
		}
		next := !drawerOpen.GetUntracked()
		if next {
			cx.DismissKeyboard()
		}
		drawerOpen.Set(next)
	}
	bindToggle(toggle)

	route := core.NewSignal(cx, nativeRoute{kind: routeChat})
	active := core.NewMemo(cx, func() nativeRoute {
		r := route.Get()
		if r.kind == routeChat && r.botID == "" {
			r.botID = s.defaultBot()
		}
		return r
	}).Get
	var sessionParent, artifactsParent nativeRoute
	s.activeRoute, s.syncWebRoute = active, route.Set
	s.open = func(next nativeRoute) {
		drawerOpen.Set(false)
		switch next.kind {
		case routeSettingsIndex:
			next = workspaceWebRoute("/settings/general")
		case routeBots:
			next = nativeRoute{kind: routeChat, botID: s.defaultBot()}
		case routeChat, routeSessions, routeBoard, routeTask, routeWeb:
		}
		previous := active()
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
		route.Set(next)
	}

	activeOverlay := func() bool { return active().isWeb() && s.webOverlayOpen.Get() }
	back := func() bool {
		switch {
		case s.switcherOpen != nil && s.switcherOpen.Get():
			s.switcherOpen.Set(false)
		case s.createBot.Get():
			s.createBot.Set(false)
		case s.search.Get():
			s.search.Set(false)
		case drawerOpen.Get():
			drawerOpen.Set(false)
		case activeOverlay():
			s.host.send("dex-native-back", true)
		default:
			if r := parentRoute(active(), sessionParent, artifactsParent); r != nil {
				s.open(*r)
			} else {
				return false
			}
		}
		return true
	}
	bindBack(back)

	cx.OnKey("mod+k", func() {
		drawerOpen.Set(false)
		s.search.Set(true)
	})

	selectedRoute := func() string {
		r := active()
		if r.kind == routeChat && r.sessionID > 0 {
			for _, session := range s.store.sidebarSessions(r.botID) {
				if session.Id == r.sessionID {
					return "/b/" + r.botID + "/s/" + strconv.FormatInt(r.sessionID, 10)
				}
			}
		}
		if r.kind == routeChat || r.kind == routeSessions {
			return "/b/" + r.botID
		}
		if r.kind == routeWeb {
			if botID, _, _, ok := botSubpage(r.path()); ok {
				return "/b/" + botID
			}
		}
		if r.isWeb() && routeTab(r) == 2 {
			return "/integrations"
		}
		return r.path()
	}

	sidebarSections := func(onCreateBot func()) []ui.SidebarSection {
		bots := ui.SidebarSection{
			TestID:  "sidebar-bots",
			Title:   locales.TabBots(cx),
			Actions: ui.Button{Icon: lucide.Plus, Label: locales.CreateBot(cx), TestID: "create-bot", Variant: ui.ButtonGhost, OnPress: onCreateBot},
		}
		for _, bot := range s.store.bots.Get() {
			if !notificationSegment(bot.ID) {
				continue
			}
			path := "/b/" + bot.ID
			destinations := []routeLabel{
				{locales.MainChat, nativeRoute{kind: routeChat, botID: bot.ID}},
				{locales.Sessions, nativeRoute{kind: routeSessions, botID: bot.ID}},
				{locales.Artifacts, workspaceWebRoute(path + "/artifacts")},
				{locales.Automations, workspaceWebRoute(path + "/automations")},
				{locales.BotSettings, workspaceWebRoute(path + "/bot")},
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
			for _, session := range s.store.sidebarSessions(bot.ID) {
				bots.Items = append(bots.Items, sidebarSessionItem(cx, bot.ID, session))
			}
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
	sidebarFooter := func(prefix string, closeDrawer bool) []core.Node {
		workspaceButton := base.Button{
			TestID: prefix + "-workspace",
			Label:  locales.SwitchWorkspace(cx),
			OnPress: func(core.PressEvent) {
				if closeDrawer {
					drawerOpen.Set(false)
				}
				s.switchWorkspace()
			},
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
			TestID:   prefix + "-settings",
			Label:    locales.TabSettings(cx),
			Selected: func() bool { return routeTab(active()) == 3 },
			OnPress: func(core.PressEvent) {
				if closeDrawer {
					drawerOpen.Set(false)
				}
				s.open(nativeRoute{kind: routeSettingsIndex})
			},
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
		return []core.Node{workspaceButton, settingsButton}
	}

	dockedSide := ui.Sidebar{
		TestID:   "desktop-sidebar",
		Selected: selectedRoute,
		OnSelect: func(path string) {
			if next, ok := parseNativeRoute(path); ok {
				s.open(next)
			}
		},
		SectionsFunc: func() []ui.SidebarSection {
			return sidebarSections(func() { s.createBot.Set(true) })
		},
	}
	searchShortcut := "mod+k"
	if ui.Touch(cx) {
		searchShortcut = ""
	}
	searchRow := core.View{
		Style: core.Style{Padding: core.Edges{Left: 10, Right: 10, Bottom: 8}, FlexShrink: core.NoShrink},
		Children: []core.Node{
			ui.SidebarButton{
				TestID:   "sidebar-search",
				Text:     locales.Search(cx),
				Icon:     lucide.Search,
				Shortcut: searchShortcut,
				Variant:  ui.SidebarButtonField,
				OnPress:  func() { s.search.Set(true) },
			},
		},
	}

	activeBotID := func() string {
		r := active()
		if r.kind == routeChat || r.kind == routeSessions {
			return r.botID
		}
		if r.kind == routeWeb {
			if botID, _, _, ok := botSubpage(r.path()); ok {
				return botID
			}
		}
		return ""
	}
	railButton := func(testID, label string, selected func() bool, onPress func(), children ...core.Node) core.Node {
		return base.Button{
			TestID:   testID,
			Label:    label,
			Selected: selected,
			OnPress:  func(core.PressEvent) { onPress() },
			Style: core.Style{
				Width:          core.Pt(36),
				Height:         core.Pt(36),
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				CornerRadius:   8,
				FlexShrink:     core.NoShrink,
				Cursor:         core.CursorDefault,
			},
			StyleFunc: footerButtonStyle(selected != nil),
			Children:  children,
		}
	}
	railDivider := func() core.Node {
		return core.View{
			Style:     core.Style{Width: core.Pt(24), Height: core.Pt(1), Margin: core.Symmetric(4, 0), FlexShrink: core.NoShrink},
			StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Border} },
		}
	}
	padRail := core.View{
		TestID: "pad-rail",
		StyleFunc: func() core.Style {
			if tier() != tierPad {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{
				Width:       core.Pt(padRailWidth),
				FlexShrink:  core.NoShrink,
				Background:  ui.Chrome(cx),
				Borders:     core.Edges{Right: 1},
				BorderColor: cx.Palette().Border,
				AlignItems:  core.AlignCenter,
				Padding:     core.Edges{Top: 8, Bottom: 8},
				Gap:         4,
			}
		},
		Children: []core.Node{
			railButton("rail-search", locales.Search(cx), nil, func() { s.search.Set(true) }, ui.Icon(lucide.Search, 16, colors.Muted)),
			railButton("rail-board", locales.TabBoard(cx), func() bool { return routeTab(active()) == 1 }, func() { s.open(nativeRoute{kind: routeBoard}) },
				ui.Icon(lucide.ListTodo, 16, colors.Muted),
				core.Show{When: func() bool { return s.store.attentionCount() > 0 }, Then: func(cx *core.Scope) core.Node {
					return core.View{
						Style:     core.Style{Position: core.Absolute, Top: core.Pt(5), Right: core.Pt(5), Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 4},
						StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Accent} },
					}
				}},
			),
			railButton("rail-integrations", locales.TabIntegrations(cx), func() bool { return routeTab(active()) == 2 }, func() { s.open(workspaceWebRoute("/integrations")) }, ui.Icon(lucide.Cable, 16, colors.Muted)),
			railDivider(),
			core.Scroll{
				Style: ui.FillRest.Merge(core.Style{Width: core.Pct(100)}),
				Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						var items []core.Node
						for _, bot := range s.store.bots.Get() {
							if !notificationSegment(bot.ID) {
								continue
							}
							botID := bot.ID
							name := cmp.Or(bot.Name, bot.ID)
							children := []core.Node{botAvatar(botID, name, 24)}
							if status := s.store.botStatus(bot); status != "" {
								children = append(children, core.View{
									Style: core.Style{Position: core.Absolute, Top: core.Pt(3), Right: core.Pt(3), Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 4},
									StyleFunc: func() core.Style {
										p := cx.Palette()
										if status == "working" {
											return core.Style{Background: p.Warning}
										}
										return core.Style{Background: p.Accent}
									},
								})
							}
							items = append(items, railButton("rail-bot-"+botID, name, func() bool { return activeBotID() == botID }, func() {
								s.open(nativeRoute{kind: routeChat, botID: botID})
							}, children...))
						}
						items = append(items, railButton("rail-create-bot", locales.CreateBot(cx), nil, func() { s.createBot.Set(true) }, ui.Icon(lucide.Plus, 16, colors.Muted)))
						return core.View{Style: core.Style{AlignItems: core.AlignCenter, Gap: 4, Padding: core.Symmetric(4, 0)}, Children: items}
					}),
				},
			},
			railDivider(),
			railButton("rail-workspace", locales.SwitchWorkspace(cx), nil, s.switchWorkspace, ui.Icon(wsIcon, 16, colors.Muted)),
			railButton("rail-settings", locales.TabSettings(cx), func() bool { return routeTab(active()) == 3 }, func() { s.open(nativeRoute{kind: routeSettingsIndex}) }, ui.Icon(lucide.Settings, 16, colors.Muted)),
		},
	}

	drawer := base.Sheet{
		TestID:        "sidebar-drawer",
		Side:          core.PlaceLeft,
		Open:          drawerOpen.Get,
		Label:         locales.Navigation(cx),
		OnOpenChange:  func(open bool, _ base.Reason) { drawerOpen.Set(open) },
		BackdropStyle: core.Style{Background: ui.Black(0.4)},
		PopupStyleFunc: func() core.Style {
			env := cx.Env()
			safe := env.SafeArea()
			top := max(safe.Top, desktop.TitleBar(cx).Top)
			drawerWidth := core.Points(280)
			if w := env.Window().Width * 0.85; w > 0 && w < drawerWidth {
				drawerWidth = w
			}
			return core.Style{
				Width:       core.Pt(drawerWidth),
				Height:      core.Pct(100),
				Background:  colors.Inset(),
				Borders:     core.Edges{Right: 1},
				BorderColor: cx.Palette().Border,
				Padding:     core.Edges{Top: top, Bottom: safe.Bottom, Left: safe.Left},
			}
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, Padding: core.Edges{Top: 8, Left: 10, Right: 10, Bottom: 8}, FlexShrink: core.NoShrink},
				Children: []core.Node{
					ui.IconButton{TestID: "close-drawer", Icon: lucide.X, Label: locales.NavCancel(cx), Size: 32, IconSize: 16, OnPress: func() { drawerOpen.Set(false) }},
					core.View{
						Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0)},
						Children: []core.Node{
							ui.SidebarButton{
								TestID:   "drawer-search",
								Text:     locales.Search(cx),
								Icon:     lucide.Search,
								Shortcut: searchShortcut,
								Variant:  ui.SidebarButtonField,
								OnPress: func() {
									drawerOpen.Set(false)
									s.search.Set(true)
								},
							},
						},
					},
				},
			},
			ui.Sidebar{
				TestID:   "drawer-sidebar",
				Selected: selectedRoute,
				OnSelect: func(path string) {
					drawerOpen.Set(false)
					if next, ok := parseNativeRoute(path); ok {
						s.open(next)
					}
				},
				SectionsFunc: func() []ui.SidebarSection {
					return sidebarSections(func() {
						drawerOpen.Set(false)
						s.createBot.Set(true)
					})
				},
			},
			core.View{
				TestID:    "drawer-footer",
				Style:     core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, Padding: core.All(8), Borders: core.Edges{Top: 1}, FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style { return core.Style{BorderColor: cx.Palette().Border} },
				Children:  sidebarFooter("drawer", true),
			},
		},
	}

	return ui.SidebarShell{
		Variant:      ui.SidebarShellPlain,
		TestID:       "workspace-shell",
		ToggleLabel:  locales.MenuToggleSidebar(cx),
		Open:         func() bool { return tier() == tierDesktop && dockedOpen.Get() },
		OnOpenChange: func(bool) { toggle() },
		Width:        width.Get,
		OnWidthChange: func(next core.Points) {
			width.Set(next)
			_ = storage.SetItem(sidebarWidthKey, strconv.FormatFloat(float64(next), 'f', -1, 64))
		},
		DefaultWidth:  240,
		MinWidth:      180,
		MaxWidth:      360,
		Sidebar:       []core.Node{searchRow, dockedSide},
		SidebarFooter: sidebarFooter("sidebar", false),
		Header: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			r := active()
			return s.chatHeading(cx, r, func() string { return s.title(cx, r) })
		})},
		Actions: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			r := active()
			if r.kind != routeChat {
				return nil
			}
			return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4}, Children: s.chatActions(cx, r, tier() == tierDesktop)}
		})},
		Content: []core.Node{
			core.View{
				Style:    ui.FillRest.Merge(core.Style{Direction: core.Row}),
				Children: []core.Node{padRail, s.routePane(active)},
			},
			drawer,
			s.commandDialog(cx),
			s.createBotDialog(cx),
		},
	}
}

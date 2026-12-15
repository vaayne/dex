package main

import (
	"cmp"
	"math"
	"net/url"
	"slices"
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

type activityDisplayMode uint8

const (
	activityHidden activityDisplayMode = iota
	activityPopover
	activitySheet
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

func parentRoute(r, sessionParent, artifactsParent nativeRoute, meta chatHeaderMeta) *nativeRoute {
	switch r.kind {
	case routeChat:
		if r.sessionID > 0 {
			if meta.hasSwitchableParent() {
				return new(meta.parentRoute(r.botID))
			}
			return new(nativeRoute{kind: routeChat, botID: r.botID})
		}
	case routeSessions:
		if sessionParent != (nativeRoute{}) {
			return &sessionParent
		}
		return new(nativeRoute{kind: routeChat})
	case routeTask:
		return new(nativeRoute{kind: routeBoard})
	case routeWeb:
		path := r.path()
		switch {
		case r.isArtifacts():
			if artifactsParent.kind == routeChat {
				return &artifactsParent
			}
		case strings.HasPrefix(path, "/board/"):
			return new(nativeRoute{kind: routeBoard})
		case strings.HasPrefix(path, "/b/"):
			if bot, section, detail, ok := botSubpage(path); ok {
				if section == "integrations" || section == "secrets" || (section == "channels" && detail != "") {
					return new(workspaceWebRoute("/b/" + bot + "/bot"))
				}
				if section == "automations" && detail != "" {
					return new(workspaceWebRoute(automationsPath + "?bot=" + url.QueryEscape(bot)))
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

func (s *workspaceShell) workspace(cx *core.Scope, bindToggle func(func()), bindBack func(func() bool)) core.Node {
	s.artifactViewer = newArtifactViewer(cx)
	cx.Effect(func() {
		if s.switcherOpen != nil && s.switcherOpen.Get() {
			s.artifactViewer.close()
		}
	})
	storage := cx.Storage()
	// Read the saved sidebar state once. A tracked Storage read subscribes
	// the whole workspace render, so each drag step or toggle would rebuild
	// the shell, drop the active resize drag, and reload the Web canvas.
	var savedOpen, savedWidth string
	cx.Untrack(func() {
		savedOpen, _ = storage.GetItem(sidebarOpenKey)
		savedWidth, _ = storage.GetItem(sidebarWidthKey)
	})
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
	var sessionParent nativeRoute
	openActivity := core.NewSignal(cx, false)
	s.recents = newRecentVisits(cx, cmp.Or(s.client.origin, localWorkspaceTarget))
	liveSessions := newLiveSessionsState(cx, s, active)
	cx.Effect(func() {
		if tier() == tierDesktop && dockedOpen.Get() {
			openActivity.Set(false)
		}
	})
	activityMode := core.NewMemo(cx, func() activityDisplayMode {
		switch tier() {
		case tierDesktop:
			if dockedOpen.Get() {
				return activityHidden
			}
			return activityPopover
		case tierPad:
			return activityPopover
		case tierMobile:
			return activitySheet
		}
		return activityHidden
	}).Get
	artifactsParent := core.NewSignal(cx, nativeRoute{})
	s.artifactsParent = artifactsParent.Get
	s.activeRoute = active
	setRoute := func(next nativeRoute, globalArtifactsEntry bool) {
		previous := active()
		openActivity.Set(false)
		artifactsParent.Set(updateArtifactsParent(artifactsParent.GetUntracked(), previous, next, globalArtifactsEntry))
		if next == previous {
			return
		}
		s.artifactViewer.close()
		if next.kind == routeSessions && previous.kind != routeSessions {
			sessionParent = previous
		}
		route.Set(next)
	}
	s.syncWebRoute = func(next nativeRoute) { setRoute(next, false) }
	s.openChatArtifacts = func(botID, artifactID string, sessionID int64) {
		setRoute(workspaceWebRoute(artifactsRoutePath(botID, artifactID, sessionID)), false)
	}
	s.open = func(next nativeRoute) {
		drawerOpen.Set(false)
		switch next.kind {
		case routeSettingsIndex:
			next = workspaceWebRoute("/settings/general")
		case routeBots:
			next = nativeRoute{kind: routeChat, botID: s.defaultBot()}
		case routeChat, routeSessions, routeBoard, routeTask, routeWeb:
		}
		setRoute(next, next.path() == artifactsPath)
	}

	// Only a removal from the Bot list invalidates an open pane. Opening a newly
	// created Bot can precede the list refresh, so an unknown ID alone is not enough.
	var previousBots []api.Bot
	cx.Effect(func() {
		bots := s.store.bots.Get()
		if bots == nil {
			return
		}
		before := previousBots
		previousBots = bots
		r := route.GetUntracked()
		id := r.botID
		if r.kind == routeWeb {
			id, _, _, _ = botSubpage(r.path())
		}
		matches := func(b api.Bot) bool { return b.ID == id }
		if id == "" || id == "default" || !slices.ContainsFunc(before, matches) || slices.ContainsFunc(bots, matches) {
			return
		}
		s.webOverlayOpen.Set(false)
		s.open(nativeRoute{kind: routeChat, botID: "default"})
	})

	activeOverlay := func() bool { return active().isWeb() && s.webOverlayOpen.Get() }
	// NSGo dismisses the native preview dialog before dispatching to the shell Back handler.
	back := func() bool {
		switch {
		case s.switcherOpen != nil && s.switcherOpen.Get():
			s.switcherOpen.Set(false)
		case s.createBot.Get():
			s.createBot.Set(false)
		case s.search.Get():
			s.search.Set(false)
		case openActivity.Get():
			openActivity.Set(false)
		case drawerOpen.Get():
			drawerOpen.Set(false)
		case activeOverlay():
			s.host.send("dex-native-back", true)
		default:
			var meta chatHeaderMeta
			if s.chatSessionMeta != nil {
				meta = s.chatSessionMeta.GetUntracked()
			}
			if r := parentRoute(active(), sessionParent, artifactsParent.GetUntracked(), meta); r != nil {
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
		if r.kind == routeChat || r.kind == routeSessions {
			return "/b/" + r.botID
		}
		if r.isArtifacts() {
			return artifactsPath
		}
		if r.isAutomations() {
			return automationsPath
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

	activeBotID := core.NewMemo(cx, func() string {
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
	}).Get
	anyAutomationFailed := func() bool {
		for _, bot := range s.store.bots.Get() {
			if bot.Activity != nil && bot.Activity.AutomationFailed {
				return true
			}
		}
		return false
	}
	dangerDot := func(testID string, style core.Style) core.Node {
		return core.View{
			TestID:    testID,
			Style:     style,
			StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Danger} },
		}
	}

	sidebarSections := func(onCreateBot func(), onNavigate func(), touch bool) []ui.SidebarSection {
		actionSize := core.Points(24)
		actionIcon := core.Points(13)
		if touch {
			actionSize = 44
			actionIcon = 16
		}
		bots := ui.SidebarSection{
			TestID:  "sidebar-bots",
			Title:   locales.TabBots(cx),
			Actions: ui.Button{Icon: lucide.Plus, Label: locales.CreateBot(cx), TestID: "create-bot", Variant: ui.ButtonGhost, OnPress: onCreateBot},
		}
		selectedBot := activeBotID()
		for _, bot := range s.store.bots.Get() {
			if !notificationSegment(bot.ID) {
				continue
			}
			botID := bot.ID
			path := "/b/" + botID
			destinations := []routeLabel{
				{locales.MainChat, nativeRoute{kind: routeChat, botID: botID}},
				{locales.Sessions, nativeRoute{kind: routeSessions, botID: botID}},
				{locales.Automations, workspaceWebRoute(automationsPath + "?bot=" + url.QueryEscape(botID))},
				{locales.BotSettings, workspaceWebRoute(path + "/bot")},
			}
			menu := []core.Node{
				ui.MenuItem{Text: locales.NewIsolatedSession(cx), OnSelect: func() { s.newIsolatedSession(cx, nativeRoute{kind: routeChat, botID: botID}) }},
			}
			for _, item := range destinations {
				menu = append(menu, ui.MenuItem{Text: item.label(cx), OnSelect: func() { s.open(item.route) }})
			}
			dot := core.Dynamic(func(cx *core.Scope) core.Node {
				status := s.store.botStatus(bot)
				if status == "" {
					return nil
				}
				return core.View{TestID: "bot-status-" + botID, Style: core.Style{Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 4}, StyleFunc: func() core.Style {
					p := cx.Palette()
					color := p.Accent
					if status == "needs" {
						color = p.Warning
					}
					return core.Style{Background: color}
				}}
			})
			name := cmp.Or(bot.Name, botID)
			rowChildren := []core.Node{
				botAvatar(botID, name, 20),
				core.Text{Content: name, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)})},
				dot,
			}
			if selectedBot == botID {
				rowChildren = append(rowChildren,
					ui.IconButton{TestID: "new-isolated-session-" + botID, Label: locales.NewIsolatedSession(cx), Icon: lucide.Plus, Size: actionSize, IconSize: actionIcon, OnPress: func() {
						s.newIsolatedSession(cx, nativeRoute{kind: routeChat, botID: botID})
					}},
					ui.IconButton{TestID: "bot-settings-" + botID, Label: locales.BotSettings(cx), Icon: lucide.Settings, Size: actionSize, IconSize: actionIcon, OnPress: func() {
						s.open(workspaceWebRoute(path + "/bot"))
					}},
				)
			}
			bots.Items = append(bots.Items, ui.SidebarItem{ID: path, Text: name, Menu: menu, Content: core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, FlexGrow: 1, MinWidth: core.Pt(0)}, Children: rowChildren,
			}})
		}
		badgeNode := core.Dynamic(func(*core.Scope) core.Node {
			boardBadge := attentionBadge(s.store.attentionCount())
			if boardBadge == "" {
				return nil
			}
			return ui.Badge{Text: boardBadge, Variant: ui.BadgeAccent}
		})
		boardItem := ui.SidebarItem{ID: "/board", Text: locales.TabBoard(cx), Content: core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexGrow: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
				ui.Icon(lucide.ListTodo, 16, ui.ColorsOf(cx).Muted), core.Text{Content: locales.TabBoard(cx), MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)})}, badgeNode,
			},
		}}
		var automationDot core.Node
		if anyAutomationFailed() {
			automationDot = dangerDot("sidebar-automations-error", core.Style{Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 4, FlexShrink: core.NoShrink})
		}
		automationsItem := ui.SidebarItem{ID: automationsPath, TestID: "sidebar-automations", Text: locales.Automations(cx), Content: core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexGrow: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
				ui.Icon(lucide.CalendarClock, 16, ui.ColorsOf(cx).Muted), core.Text{Content: locales.Automations(cx), MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)})}, automationDot,
			},
		}}
		artifactsItem := ui.SidebarItem{ID: artifactsPath, TestID: "sidebar-artifacts", Text: locales.Artifacts(cx), Icon: lucide.FolderOpen}
		integrationsItem := ui.SidebarItem{ID: "/integrations", Text: locales.TabIntegrations(cx), Content: core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexGrow: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
				ui.Icon(lucide.Cable, 16, ui.ColorsOf(cx).Muted), core.Text{Content: locales.TabIntegrations(cx), MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)})},
			},
		}}
		sessionsSection := ui.SidebarSection{
			TestID: "sidebar-sessions",
			Title:  locales.Sessions(cx),
			Actions: ui.Button{
				TestID:  "sidebar-sessions-all",
				Text:    "All →",
				Variant: ui.ButtonGhost,
				OnPress: func() {
					if onNavigate != nil {
						onNavigate()
					}
					s.open(nativeRoute{kind: routeSessions})
				},
			},
			Note: s.liveSessionsList(cx, liveSessionsSidebar, touch, liveSessions, active, onNavigate, nil),
		}
		return []ui.SidebarSection{{Items: []ui.SidebarItem{boardItem, automationsItem, artifactsItem, integrationsItem}}, bots, sessionsSection}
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
		footerSize := core.Points(32)
		if closeDrawer {
			footerSize = 44
		}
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
				MinHeight:    core.Pt(footerSize),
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
				Width:          core.Pt(footerSize),
				Height:         core.Pt(footerSize),
				FlexShrink:     core.NoShrink,
				CornerRadius:   8,
				Cursor:         core.CursorDefault,
			},
			StyleFunc: footerButtonStyle(true),
			Children: []core.Node{
				ui.Icon(lucide.Settings, 16, colors.Muted),
				core.Show{When: func() bool { return s.store.providerErrors.Get() > 0 }, Then: func(*core.Scope) core.Node {
					return dangerDot(prefix+"-settings-error", core.Style{Position: core.Absolute, Top: core.Pt(5), Right: core.Pt(5), Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 4})
				}},
			},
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
			return sidebarSections(func() { s.createBot.Set(true) }, nil, false)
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
			railButton("rail-automations", locales.Automations(cx), func() bool { return active().isAutomations() }, func() { s.open(workspaceWebRoute(automationsPath)) },
				ui.Icon(lucide.CalendarClock, 16, colors.Muted),
				core.Show{When: anyAutomationFailed, Then: func(*core.Scope) core.Node {
					return dangerDot("rail-automations-error", core.Style{Position: core.Absolute, Top: core.Pt(5), Right: core.Pt(5), Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 4})
				}},
			),
			railButton("rail-artifacts", locales.Artifacts(cx), func() bool { return active().isArtifacts() }, func() { s.open(workspaceWebRoute(artifactsPath)) }, ui.Icon(lucide.FolderOpen, 16, colors.Muted)),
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
									TestID: "rail-bot-status-" + botID,
									Style:  core.Style{Position: core.Absolute, Top: core.Pt(3), Right: core.Pt(3), Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 4},
									StyleFunc: func() core.Style {
										p := cx.Palette()
										if status == "needs" {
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
			railButton("rail-settings", locales.TabSettings(cx), func() bool { return routeTab(active()) == 3 }, func() { s.open(nativeRoute{kind: routeSettingsIndex}) },
				ui.Icon(lucide.Settings, 16, colors.Muted),
				core.Show{When: func() bool { return s.store.providerErrors.Get() > 0 }, Then: func(*core.Scope) core.Node {
					return dangerDot("rail-settings-error", core.Style{Position: core.Absolute, Top: core.Pt(5), Right: core.Pt(5), Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 4})
				}},
			),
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
					ui.IconButton{TestID: "close-drawer", Icon: lucide.X, Label: locales.NavCancel(cx), Size: 44, IconSize: 16, OnPress: func() { drawerOpen.Set(false) }},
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
					}, func() { drawerOpen.Set(false) }, true)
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
		Actions: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4},
				Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						r := active()
						if r.kind != routeChat {
							return nil
						}
						controls := s.chatActions(cx, r, tier(), tier() == tierDesktop)
						if len(controls) == 0 {
							return nil
						}
						return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4}, Children: controls}
					}),
					core.Dynamic(func(cx *core.Scope) core.Node {
						switch activityMode() {
						case activityHidden:
							return nil
						case activityPopover:
							return s.activityControl(cx, openActivity, false, active, liveSessions)
						case activitySheet:
							return s.activityControl(cx, openActivity, true, active, liveSessions)
						}
						return nil
					}),
				},
			},
		},
		Content: []core.Node{
			core.View{
				Style:    ui.FillRest.Merge(core.Style{Direction: core.Row}),
				Children: []core.Node{padRail, s.routePane(active)},
			},
			drawer,
			s.commandDialog(cx),
			s.createBotDialog(cx),
			s.artifactViewer.dialog(cx),
		},
	}
}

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
		case path == "/settings" || strings.HasPrefix(path, "/settings/"):
			return 3
		case strings.HasPrefix(path, "/board/"):
			return 1
		}
	}
	return 0
}

func botSettingsChild(section, detail string) bool {
	return section == "integrations" || section == "secrets" || (section == "channels" && detail != "")
}

func parentRoute(r nativeRoute, sessionParent *nativeRoute, listParent nativeRoute, meta chatHeaderMeta) *nativeRoute {
	switch r.kind {
	case routeChat:
		if r.sessionID > 0 {
			if meta.hasSwitchableParent() {
				return new(meta.parentRoute(r.botID))
			}
			return new(nativeRoute{kind: routeChat, botID: r.botID})
		}
	case routeSessions:
		if sessionParent != nil {
			return sessionParent
		}
		return new(nativeRoute{kind: routeChat})
	case routeTask:
		return new(nativeRoute{kind: routeBoard})
	case routeWeb:
		path := r.path()
		switch {
		case r.isArtifacts():
			if listParent.kind == routeChat {
				return &listParent
			}
		case strings.HasPrefix(path, "/board/"):
			return new(nativeRoute{kind: routeBoard})
		case strings.HasPrefix(path, "/b/"):
			if bot, section, detail, ok := botSubpage(path); ok {
				if botSettingsChild(section, detail) {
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
	tier := core.NewMemo(cx, func() layoutTier { return windowLayoutTier(cx.Env().Window()) }).Get
	var savedOpen, savedWidth string
	cx.Untrack(func() {
		savedOpen, _ = storage.GetItem(sidebarOpenKey)
		savedWidth, _ = storage.GetItem(sidebarWidthKey)
	})
	touch := touchPlatform(cx)
	rootsInSidebar := workspaceSidebar(cx)
	android := androidPlatform(cx)
	split := touch && !android
	s.sessionsOpen = core.NewSignal(cx, false)
	s.reload = core.NewSignal(cx, 0)
	// Touch tablets (iPad) keep a docked sidebar in the HIG 320-360pt band at
	// every width; pointer windows keep the resizable 180-360pt sidebar.
	sidebarMinWidth, sidebarDefaultWidth := core.Points(180), core.Points(240)
	if touch {
		sidebarMinWidth, sidebarDefaultWidth = 320, 320
		if split {
			sidebarDefaultWidth = 340
		}
	}
	value, err := strconv.ParseFloat(savedWidth, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		value = float64(sidebarDefaultWidth)
	}
	width := core.NewSignal(cx, core.Points(max(float64(sidebarMinWidth), min(360, value))))
	sizes := shellSizes(cx)
	dockedOpen := core.NewSignal(cx, android || savedOpen != "false")
	landscape := func() bool { w := cx.Env().Window(); return split && w.Width > w.Height }
	docked := func() bool { return tier() == tierDesktop || split && tier() == tierPad }
	visible := func() bool { return docked() && (landscape() || dockedOpen.Get()) }
	setDockedOpen := func(next bool) { dockedOpen.Set(next); _ = storage.SetItem(sidebarOpenKey, strconv.FormatBool(next)) }
	drawerOpen := core.NewSignal(cx, false)
	var drawerTrigger *core.Ref

	cx.Effect(func() {
		// A docked sidebar (Desktop, or touch Pad) never also opens the drawer.
		if docked() {
			drawerOpen.Set(false)
		}
	})
	toggle := func() {
		if docked() {
			setDockedOpen(!dockedOpen.GetUntracked())
			return
		}
		next := !drawerOpen.GetUntracked()
		if next {
			drawerTrigger = core.FocusedRef(cx)
			cx.DismissKeyboard()
		}
		drawerOpen.Set(next)
	}
	var onOpenChange func(bool)
	if !touch {
		bindToggle(toggle)
		onOpenChange = func(bool) { toggle() }
	}
	tabs := func() bool { return touch && tier() == tierMobile }
	s.quota = core.NewSignal(cx, (*quotaSummary)(nil))
	s.quotaVisibility = func() any {
		if tabs() {
			return "phone"
		}
		return android || visible() || tier() == tierPad && !split || drawerOpen.Get()
	}
	workspace := cmp.Or(s.client.origin, localWorkspaceTarget)
	key := "dex-last-route:" + workspace
	initial := nativeRoute{kind: routeChat}
	if touch {
		cx.Untrack(func() {
			if tabs() {
				initial = nativeRoute{kind: routeBots}
			}
			raw, _ := storage.GetItem(key)
			if saved, ok := parseNativeRoute(raw); ok && (saved.kind != routeBots || tabs() || rootsInSidebar) {
				initial = saved
				if saved.kind == routeSettingsIndex {
					initial = workspaceWebRoute(map[bool]string{true: "/settings", false: "/settings/general"}[tabs()])
				}
			}
		})
	}

	route := core.NewSignal(cx, initial)
	active := core.NewMemo(cx, func() nativeRoute {
		r := route.Get()
		if r.kind == routeChat && r.botID == "" {
			r.botID = cmp.Or(s.defaultBot(), "default")
		}
		return r
	}).Get
	if touch {
		cx.Effect(func() {
			r := active()
			if r.kind == routeBots && !tabs() && !rootsInSidebar {
				route.Set(nativeRoute{kind: routeChat})
				return
			}
			if path := r.path(); path != "" {
				_ = storage.SetItem(key, path)
			}
		})
	}
	var sessionParent *nativeRoute
	var directFromBots bool
	listParent := core.NewSignal(cx, updateListParent(nativeRoute{}, nativeRoute{}, initial, false))
	s.listParent = listParent.Get
	s.activeRoute = active
	// The Board stack and Bot settings can both start in a child Chat.
	chatChild := func(r, from nativeRoute) bool {
		if !stackNavigation(cx) || from.kind != routeChat {
			return false
		}
		bot, section, detail, _ := botSubpage(r.webPath)
		return r.kind == routeBoard || r.kind == routeTask || bot == from.botID && (section == "bot" || botSettingsChild(section, detail))
	}
	setRoute := func(next nativeRoute, globalListEntry bool) {
		previous := active()
		from := listParent.GetUntracked()
		if chatChild(next, previous) {
			listParent.Set(previous)
		} else if !chatChild(previous, from) || !chatChild(next, from) {
			listParent.Set(updateListParent(from, previous, next, globalListEntry))
		}
		if next == previous {
			return
		}
		s.artifactViewer.close()
		directFromBots = previous.kind == routeBots && next.kind == routeChat
		if next.kind == routeSessions && previous.kind != routeSessions {
			sessionParent = &previous
		}
		s.quota.Set(nil)
		route.Set(next)
	}
	s.syncWebRoute = func(next nativeRoute) {
		drawerOpen.Set(false)
		setRoute(next, false)
	}
	s.openChatArtifacts = func(botID, artifactID string, sessionID int64) {
		setRoute(workspaceWebRoute(artifactsRoutePath(botID, artifactID, sessionID)), false)
	}
	s.open = func(next nativeRoute) {
		s.sessionsOpen.Set(false)
		drawerOpen.Set(false)
		switch next.kind {
		case routeSettingsIndex:
			next = workspaceWebRoute(map[bool]string{true: "/settings", false: "/settings/general"}[tabs()])
		case routeBots:
			if !tabs() && !rootsInSidebar {
				next = nativeRoute{kind: routeChat, botID: s.defaultBot()}
			}
		case routeChat, routeSessions, routeBoard, routeTask, routeWeb:
		}
		setRoute(next, next.path() == artifactsPath || next.path() == automationsPath)
	}

	// Only a removal from the Bot list invalidates an open pane. Opening a newly
	// created Bot can precede the list refresh, so an unknown ID alone is not enough.
	var previousBots []navigationBot
	cx.Effect(func() {
		bots := s.store.model().Bots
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
		matches := func(b navigationBot) bool { return b.ID == id }
		if id == "" || id == "default" || !slices.ContainsFunc(before, matches) || slices.ContainsFunc(bots, matches) {
			return
		}
		s.webOverlayOpen.Set(false)
		s.open(nativeRoute{kind: routeChat, botID: "default"})
	})

	activeOverlay := func() bool { return active().isWeb() && s.webOverlayOpen.Get() }
	parent := func() *nativeRoute {
		r := active()
		if directFromBots && r.kind == routeChat {
			return new(nativeRoute{kind: routeBots})
		}
		from := listParent.Get()
		p := parentRoute(r, sessionParent, from, s.chatSessionMeta.Get())
		// Detail pages first return to Board or Bot settings, then to the source Chat.
		if chatChild(r, from) && (p == nil || p.kind == routeChat) {
			return &from
		}
		if p != nil || !tabs() {
			return p
		}
		return tabParent(r, from)
	}
	s.showTabBar = func() bool {
		return tabs() && (phoneNav(cx) || parent() == nil) && !activeOverlay() && !s.sessionsOpen.Get() && !s.search.Get() && !s.createBot.Get() && !s.switcherOpen.Get() && cx.Env().KeyboardHeight() == 0
	}
	s.showBack = func() bool { return (tabs() || rootsInSidebar) && (activeOverlay() || parent() != nil) }
	// NSGo dismisses the native preview dialog before dispatching to the shell Back handler.
	back := func() bool {
		switch {
		case s.switcherOpen != nil && s.switcherOpen.Get():
			s.switcherOpen.Set(false)
		case s.sessionsOpen.Get():
			s.sessionsOpen.Set(false)
		case s.createBot.Get():
			s.createBot.Set(false)
		case s.search.Get():
			s.search.Set(false)
		case drawerOpen.Get():
			drawerOpen.Set(false)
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

	cx.OnKey("mod+k", func() {
		drawerOpen.Set(false)
		s.search.Set(true)
	})

	// Bot and Main Chat open the same route. Keep their keyboard positions
	// distinct in NSGo, which keys rows across the entire sidebar.
	sessionsExpanded := core.NewSignal(cx, true)
	mainInSessions := core.NewSignal(cx, false)
	selectRow := func(id string) {
		key, bot := strings.CutPrefix(id, "bot:")
		// Only Main has a session key with a zero ID.
		mainInSessions.Set(!bot && strings.HasSuffix(key, ":0"))
		s.selectAction(key)
	}
	selectedRoute := func() string {
		r := active()
		if r.kind == routeSessions {
			return "sessions"
		}
		if r.isArtifacts() {
			return "openArtifacts"
		}
		if r.isAutomations() {
			return "openAutomations"
		}
		if r.kind == routeChat {
			if main := s.chatSessionMain.Get(); main != nil && *main {
				r.sessionID = 0
			}
			key := nativeAction{Action: "openSession", BotID: r.botID, SessionID: r.sessionID}.key()
			if r.sessionID == 0 && (!mainInSessions.Get() || !sessionsExpanded.Get()) {
				return "bot:" + key
			}
			return key
		}
		return navigationItems[routeTab(r)]
	}
	dangerDot := func(testID string, style core.Style) core.Node {
		return core.View{
			TestID:    testID,
			Style:     style,
			StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Danger} },
		}
	}

	rootIcons := map[string]func() *core.SVG{"bots": lucide.Bot, "board": lucide.ListTodo, "integrations": lucide.Cable, "settings": lucide.Settings}
	sidebarSections := func(onCreateBot func()) []ui.SidebarSection {
		rowMin := core.Points(0)
		if touch {
			rowMin = sizes.Target
		}
		bots := ui.SidebarSection{
			TestID:  "sidebar-bots",
			Title:   locales.TabBots(cx),
			Actions: ui.Button{Icon: lucide.Plus, Label: locales.CreateBot(cx), TestID: "create-bot", Variant: ui.ButtonGhost, OnPress: onCreateBot, Style: core.Style{MinWidth: core.Pt(rowMin), MinHeight: core.Pt(rowMin)}},
		}
		for _, bot := range s.store.model().Bots {
			if !notificationSegment(bot.ID) {
				continue
			}
			botID := bot.ID
			path := nativeAction{Action: "openSession", BotID: botID}.key()
			menu := s.botMenu(cx, botID, false)
			bots.Items = append(bots.Items, ui.SidebarItem{
				ID: "bot:" + path, Text: cmp.Or(bot.Name, botID), Menu: menu,
				Leading: s.botAvatarNode(botID, sizes.Avatar), LeadingWidth: sizes.Avatar,
				Trailing: core.Dynamic(func(*core.Scope) core.Node {
					for _, b := range s.store.model().Bots {
						if b.ID == botID && b.Unread > 0 {
							return ui.Badge{Text: attentionBadge(b.Unread), Variant: ui.BadgeAccent}
						}
					}
					return nil
				}),
			})
		}
		m := s.store.model()
		roots := ui.SidebarSection{TestID: "workspace-roots"}
		if rootsInSidebar {
			roots.Title = locales.Workspace(cx)
		}
		var shortcuts []ui.SidebarItem
		var sessions []ui.SidebarSection
		for _, item := range m.Items {
			switch item.ID {
			case "bots", "board", "integrations", "settings":
				if !rootsInSidebar && (item.ID == "bots" || item.ID == "settings") {
					continue
				}
				icon := rootIcons[item.ID]
				label := rootLabel(cx, item.ID)
				nodes := []core.Node{ui.Icon(icon, 16, ui.ColorsOf(cx).Muted), core.Text{Content: label, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1})}}
				nodes = append(nodes, core.Dynamic(func(*core.Scope) core.Node {
					if n := s.store.model().badge(item.ID); n > 0 {
						return ui.Badge{Text: attentionBadge(n), Variant: ui.BadgeAccent}
					}
					return nil
				}))
				roots.Items = append(roots.Items, ui.SidebarItem{TestID: "workspace-" + item.ID, ID: item.ID, Text: label, Content: core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexGrow: 1, MinHeight: core.Pt(rowMin)}, Children: nodes}})
				if item.ID == "board" {
					shortcuts = []ui.SidebarItem{{TestID: "sidebar-automations", ID: "openAutomations", Text: locales.Automations(cx), Icon: lucide.CalendarClock}, {TestID: "sidebar-artifacts", ID: "openArtifacts", Text: locales.Artifacts(cx), Icon: lucide.FolderOpen}}
					if !rootsInSidebar {
						roots.Items = append(roots.Items, shortcuts...)
					}
				}
			case "sessions":
				groups := s.sessionSections(cx, false)
				if rootsInSidebar {
					section := ui.SidebarSection{TestID: "sidebar-sessions", Title: locales.Sessions(cx), Collapsible: true, Open: sessionsExpanded.Get, OnOpenChange: sessionsExpanded.Set}
					main := nativeAction{Action: "openSession", BotID: m.CurrentBotID}.key()
					// An active Main session already has a row with its status and menu.
					listed := slices.ContainsFunc(groups, func(group ui.SidebarSection) bool {
						return slices.ContainsFunc(group.Items, func(item ui.SidebarItem) bool { return strings.TrimPrefix(item.ID, "unread:") == main })
					})
					if notificationSegment(m.CurrentBotID) && !listed {
						section.Items = []ui.SidebarItem{{TestID: "sidebar-main", ID: main, Text: locales.MainChat(cx), Icon: lucide.House}}
					}
					sessions = append(sessions, section)
					if !sessionsExpanded.Get() {
						continue
					}
				}
				sessions = append(sessions, groups...)
				sessions = append(sessions, ui.SidebarSection{Items: []ui.SidebarItem{{ID: item.ID, TestID: "sidebar-all-sessions", Text: locales.AllSessions(cx), Icon: lucide.Activity}}})
			}
		}
		if rootsInSidebar && len(shortcuts) > 0 {
			sessions = append(sessions, ui.SidebarSection{Items: shortcuts})
		}
		return append([]ui.SidebarSection{roots, bots}, sessions...)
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
		if touch {
			footerSize = sizes.Target
		}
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
				CornerRadius: 6,
				Cursor:       core.CursorDefault,
			},
			StyleFunc: footerButtonStyle(false),
			Children: []core.Node{
				core.Dynamic(func(cx *core.Scope) core.Node {
					status := ui.ColorsOf(cx).Muted
					if s.store.connected.Get() {
						status = ui.ColorsOf(cx).Up
					}
					return core.View{TestID: prefix + "-server-status", Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4, FlexShrink: core.NoShrink}, StyleFunc: func() core.Style { return core.Style{Background: status()} }}
				}),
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
				s.selectAction("settings")
			},
			Style: core.Style{
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				Width:          core.Pt(footerSize),
				Height:         core.Pt(footerSize),
				FlexShrink:     core.NoShrink,
				CornerRadius:   6,
				Cursor:         core.CursorDefault,
			},
			StyleFunc: footerButtonStyle(true),
			Children: []core.Node{
				ui.Icon(lucide.Settings, 16, colors.Muted),
				core.Show{When: func() bool { return s.store.model().badge("settings") > 0 }, Then: func(*core.Scope) core.Node {
					return dangerDot(prefix+"-settings-error", core.Style{Position: core.Absolute, Top: core.Pt(5), Right: core.Pt(5), Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4})
				}},
			},
		}
		footer := []core.Node{workspaceButton}
		if !rootsInSidebar {
			footer = append(footer, settingsButton)
		}
		var dismiss func() *core.Ref
		if closeDrawer {
			dismiss = func() *core.Ref {
				drawerOpen.Set(false)
				return drawerTrigger
			}
		}
		// The docked footer is its own status area: quota above the server
		// (workspace) and Settings row, set off by a rule from the navigation.
		statusStyle := core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 6}
		if !closeDrawer {
			statusStyle.Borders = core.Edges{Top: 1}
			statusStyle.Padding = core.Edges{Top: 8}
		}
		return []core.Node{core.View{
			TestID:    prefix + "-status",
			Style:     statusStyle,
			StyleFunc: func() core.Style { return core.Style{BorderColor: cx.Palette().Border} },
			Children: []core.Node{
				s.quotaButton(prefix, func() bool { return closeDrawer || width.Get() > 225 }, footerSize, dismiss),
				core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4}, Children: footer},
			},
		}}
	}

	dockedSide := ui.Sidebar{
		TestID:   "desktop-sidebar",
		Selected: selectedRoute,
		OnSelect: selectRow,
		SectionsFunc: func() []ui.SidebarSection {
			return sidebarSections(func() { s.createBot.Set(true) })
		},
	}
	searchShortcut := "mod+k"
	if ui.Touch(cx) {
		searchShortcut = ""
	}
	searchRow := core.View{
		Style: core.Style{Padding: core.Edges{Left: 8, Right: 8, Bottom: 8}, FlexShrink: core.NoShrink},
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

	railWidth, railTarget, railIcon := padRailWidth, core.Points(36), core.Points(16)
	if android {
		railWidth, railIcon = 80, sizes.HeaderIcon
	}
	if touch {
		railTarget = sizes.Target
	}
	railButton := func(testID, label string, selected func() bool, onPress func(), children ...core.Node) core.Node {
		width, height, radius := railTarget, railTarget, core.Points(6)
		if android && selected != nil {
			width, height, radius = railWidth-4, 64, 24
			children = append(children, core.Text{Content: label, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{TextOverflow: core.EllipsizeTail}), StyleFunc: ui.Colored(colors.Text)})
		}
		return base.Button{
			TestID:   testID,
			Label:    label,
			Selected: selected,
			OnPress:  func(core.PressEvent) { onPress() },
			Style: core.Style{
				Width:          core.Pt(width),
				Height:         core.Pt(height),
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				CornerRadius:   radius,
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
	railRoots := func() core.Node {
		return core.Each(func() []navigationItem { return s.store.model().Items }, func(item navigationItem) string { return item.ID }, func(cx *core.Scope, read func() navigationItem, _ func() int) core.Node {
			id := read().ID
			selected := func() bool {
				r := active()
				// The Android Rail has a Sessions destination. The phone bar groups it under Bots.
				if android && r.kind == routeSessions {
					return id == "sessions"
				}
				return navigationItems[routeTab(r)] == id
			}
			if android && id == "sessions" {
				return railButton("rail-sessions", locales.Sessions(cx), selected, func() { s.sessionsOpen.Set(true) }, ui.Icon(lucide.Activity, sizes.HeaderIcon, colors.Muted))
			}
			icon := rootIcons[id]
			if icon == nil {
				return nil
			}
			return railButton("rail-"+id, rootLabel(cx, id), selected, func() { s.selectAction(id) },
				ui.Icon(icon, railIcon, colors.Muted),
				core.Show{When: func() bool { return read().Badge > 0 }, Then: func(*core.Scope) core.Node {
					return dangerDot("rail-"+id+"-badge", core.Style{Position: core.Absolute, Top: core.Pt(5), Right: core.Pt(5), Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4})
				}})
		})
	}
	padRail := core.View{
		TestID: "pad-rail",
		StyleFunc: func() core.Style {
			// iPad docks the full sidebar instead of the icon rail.
			collapsed := rootsInSidebar && tier() == tierDesktop && !dockedOpen.Get()
			if split || tier() != tierPad && !collapsed {
				return core.Style{Display: core.DisplayNone}
			}
			// The rail spans the window. Keep the first button below the title bar.
			top := cx.Env().SafeArea().Top
			if rootsInSidebar && !android {
				top = max(top, ui.ShellHeaderHeight(cx))
			}
			return core.Style{
				Width:       core.Pt(railWidth),
				Height:      core.Pct(100),
				FlexShrink:  core.NoShrink,
				Background:  ui.Chrome(cx),
				Borders:     core.Edges{Right: 1},
				BorderColor: cx.Palette().Border,
				AlignItems:  core.AlignCenter,
				Padding:     core.Edges{Top: top + 8, Bottom: 8},
				Gap:         4,
			}
		},
		Children: []core.Node{
			core.Dynamic(func(*core.Scope) core.Node {
				if android {
					return railButton("open-drawer", locales.MenuToggleSidebar(cx), nil, toggle, ui.Icon(lucide.Menu, sizes.HeaderIcon, colors.Text))
				}
				if rootsInSidebar {
					return railRoots()
				}
				return core.Group{
					railButton("open-drawer", locales.MenuToggleSidebar(cx), nil, toggle,
						ui.Icon(lucide.PanelLeft, sizes.HeaderIcon, colors.Text),
						core.Show{When: func() bool { return s.store.model().badge("board") > 0 }, Then: func(mc *core.Scope) core.Node {
							return core.View{TestID: "menu-needs-badge", Style: core.Style{Position: core.Absolute, Top: core.Pt(5), Right: core.Pt(5), Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4}, StyleFunc: func() core.Style {
								return core.Style{Background: mc.Palette().Colors["warningSolid"]}
							}}
						}},
					),
					railButton("rail-search", locales.Search(cx), nil, func() { s.search.Set(true) }, ui.Icon(lucide.Search, 16, colors.Muted)),
					railButton("rail-board", locales.TabBoard(cx), func() bool { return routeTab(active()) == 1 }, func() { s.selectAction("board") },
						ui.Icon(lucide.ListTodo, 16, colors.Muted),
						core.Show{When: func() bool { return s.store.model().badge("board") > 0 }, Then: func(cx *core.Scope) core.Node {
							return core.View{
								Style:     core.Style{Position: core.Absolute, Top: core.Pt(5), Right: core.Pt(5), Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4},
								StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Accent} },
							}
						}},
					),
					railButton("rail-automations", locales.Automations(cx), func() bool { return active().isAutomations() }, func() { s.selectAction("openAutomations") },
						ui.Icon(lucide.CalendarClock, 16, colors.Muted),
					),
					railButton("rail-artifacts", locales.Artifacts(cx), func() bool { return active().isArtifacts() }, func() { s.selectAction("openArtifacts") }, ui.Icon(lucide.FolderOpen, 16, colors.Muted)),
					railButton("rail-integrations", locales.TabIntegrations(cx), func() bool { return routeTab(active()) == 2 }, func() { s.selectAction("integrations") }, ui.Icon(lucide.Cable, 16, colors.Muted)),
				}
			}),
			railDivider(),
			core.Scroll{
				Style: ui.FillRest.Merge(core.Style{Width: core.Pct(100)}),
				Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						if android {
							return railRoots()
						}
						var items []core.Node
						for _, bot := range s.store.model().Bots {
							if !notificationSegment(bot.ID) {
								continue
							}
							botID := bot.ID
							name := cmp.Or(bot.Name, bot.ID)
							children := []core.Node{s.botAvatarNode(botID, 24)}
							if bot.Unread > 0 {
								children = append(children, ui.Badge{Text: attentionBadge(bot.Unread), Variant: ui.BadgeAccent})
							}
							items = append(items, railButton("rail-bot-"+botID, name, func() bool { return s.store.model().CurrentBotID == botID }, func() {
								s.action(nativeAction{Action: "openSession", BotID: botID})
							}, children...))
						}
						items = append(items, railButton("rail-create-bot", locales.CreateBot(cx), nil, func() { s.createBot.Set(true) }, ui.Icon(lucide.Plus, 16, colors.Muted)))
						for _, item := range s.store.model().Items {
							if item.ID == "sessions" {
								items = append(items, railDivider(), railButton("rail-sessions", locales.Sessions(cx), func() bool { return active().kind == routeSessions }, func() { s.sessionsOpen.Set(true) }, ui.Icon(lucide.Activity, 16, colors.Muted)))
							}
						}
						return core.View{Style: core.Style{AlignItems: core.AlignCenter, Gap: 4, Padding: core.Symmetric(4, 0)}, Children: items}
					}),
				},
			},
			railDivider(),
			railButton("rail-workspace", locales.SwitchWorkspace(cx), nil, s.switchWorkspace, ui.Icon(wsIcon, 16, colors.Muted)),
			s.quotaButton("rail", nil, railTarget, nil),
			core.Dynamic(func(*core.Scope) core.Node {
				if rootsInSidebar {
					return railButton("rail-search", locales.Search(cx), nil, func() { s.search.Set(true) }, ui.Icon(lucide.Search, 16, colors.Muted))
				}
				return railButton("rail-settings", locales.TabSettings(cx), func() bool { return routeTab(active()) == 3 }, func() { s.selectAction("settings") },
					ui.Icon(lucide.Settings, 16, colors.Muted),
					core.Show{When: func() bool { return s.store.model().badge("settings") > 0 }, Then: func(*core.Scope) core.Node {
						return dangerDot("rail-settings-error", core.Style{Position: core.Absolute, Top: core.Pt(5), Right: core.Pt(5), Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4})
					}},
				)
			}),
		},
	}

	drawer := base.Sheet{
		TestID:        "sidebar-drawer",
		Side:          core.PlaceLeft,
		Open:          drawerOpen.Get,
		Label:         locales.Navigation(cx),
		OnOpenChange:  func(open bool, _ base.Reason) { drawerOpen.Set(open) },
		BackdropStyle: core.Style{Background: cx.Palette().Colors["overlayStrong"]},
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
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, Padding: core.Edges{Top: 8, Left: 8, Right: 8, Bottom: 8}, FlexShrink: core.NoShrink},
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
				OnSelect: func(id string) { drawerOpen.Set(false); selectRow(id) },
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

	largeTitle := func() bool {
		if !tabs() {
			return false
		}
		r := active()
		path, _, _ := strings.Cut(r.path(), "?")
		return r.kind == routeBots || r.kind == routeBoard || path == "/integrations" || path == "/settings" || path == "/settings/general"
	}
	heading := func(cx *core.Scope) core.Node {
		style := core.Style{Padding: core.Symmetric(4, 20), FlexShrink: core.NoShrink}
		var titleScale float32
		if phoneNav(cx) {
			titleScale = 1.1
			style.Padding = core.Symmetric(0, 8)
			style.FlexShrink = core.Shrink(1)
		}
		return core.View{TestID: "route-header", Style: style, Children: []core.Node{
			core.Text{ContentFunc: func() string { return s.title(cx, active()) }, Role: core.RoleHeader, MaxLines: 1, MaxFontSizeMultiplier: titleScale, Style: core.Style{FontSize: sizes.TitleLg, FontWeight: sizes.WeightTitle}, StyleFunc: ui.Colored(colors.Text)},
		}}
	}
	content := []core.Node{
		core.Show{When: func() bool { return largeTitle() && !phoneNav(cx) }, Then: heading},
		core.View{
			Style:    ui.FillRest.Merge(core.Style{Direction: core.Row}),
			Children: []core.Node{s.routePane(active)},
		},
		core.Show{When: s.showTabBar, Then: s.tabBar},
	}
	// The desktop-style sidebar drawer is not mounted on iPhone, which
	// navigates with the tab bar and stack. iPad, Android, and macOS keep
	// their existing drawer path.
	if showSidebarDrawer(cx) {
		content = append(content, drawer)
	}
	content = append(content, s.sessionsSheet(cx), s.commandDialog(cx), s.createBotDialog(cx), s.artifactViewer.dialog(cx))
	layout := ui.SidebarShell{
		Variant:      ui.SidebarShellPlain,
		TestID:       "workspace-shell",
		ToggleLabel:  locales.MenuToggleSidebar(cx),
		Open:         visible,
		OnOpenChange: onOpenChange,
		Width:        width.Get,
		OnWidthChange: func(next core.Points) {
			width.Set(next)
			_ = storage.SetItem(sidebarWidthKey, strconv.FormatFloat(float64(next), 'f', -1, 64))
		},
		DefaultWidth: sidebarDefaultWidth,
		MinWidth:     sidebarMinWidth,
		MaxWidth:     360,
		// Search is the sidebar list's first row on every tier: on macOS the
		// title bar already carries the traffic lights and the shell toggle, so
		// sharing that row would squeeze the field.
		Sidebar:       []core.Node{searchRow, dockedSide},
		SidebarFooter: sidebarFooter("sidebar", false),
		Header: []core.Node{core.Dynamic(func(menuCx *core.Scope) core.Node {
			if split && docked() && !landscape() {
				return ui.IconButton{TestID: "toggle-split", Label: locales.MenuToggleSidebar(cx), Icon: lucide.PanelLeft, Size: sizes.Target, IconSize: sizes.HeaderIcon, OnPress: toggle}
			}
			if !showSidebarDrawer(menuCx) || !tabs() || active().kind == routeBots || android && !largeTitle() {
				return nil
			}
			return base.Button{
				TestID: "open-drawer", Label: locales.MenuToggleSidebar(menuCx),
				OnPress: func(core.PressEvent) { toggle() },
				Style:   core.Style{Width: core.Pt(sizes.Target), Height: core.Pt(sizes.Target), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Cursor: core.CursorDefault},
				Children: []core.Node{
					ui.Icon(lucide.PanelLeft, sizes.HeaderIcon, colors.Text),
					core.Show{
						When: func() bool { return s.store.model().badge("board") > 0 },
						Then: func(*core.Scope) core.Node {
							return core.View{TestID: "menu-needs-badge", Style: core.Style{Position: core.Absolute, Top: core.Pt(5), Right: core.Pt(5), Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4}, StyleFunc: func() core.Style {
								return core.Style{Background: menuCx.Palette().Colors["warningSolid"]}
							}}
						},
					},
				},
			}
		}), core.Dynamic(func(cx *core.Scope) core.Node {
			if !s.showBack() {
				return nil
			}
			icon, reverse := lucide.ChevronLeft, lucide.ChevronRight
			if android {
				icon, reverse = lucide.ArrowLeft, lucide.ArrowRight
			}
			if cx.Env().RTL() {
				icon = reverse
			}
			if r := active(); !android && r.kind == routeChat && r.sessionID == 0 && !activeOverlay() && !largeHeaderText(cx) {
				return base.Button{TestID: "mobile-back", Label: locales.TabBots(cx), OnPress: func(core.PressEvent) { back() }, Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, MinHeight: core.Pt(sizes.Target), MinWidth: core.Pt(sizes.Target)}, Children: []core.Node{
					ui.Icon(icon, sizes.HeaderIcon, colors.Accent), core.Text{Content: locales.TabBots(cx), Style: core.Style{FontSize: sizes.Body}, StyleFunc: ui.Colored(colors.Accent)},
				}}
			}
			return ui.IconButton{TestID: "mobile-back", Icon: icon, Label: locales.Back(cx), Size: sizes.Target, IconSize: sizes.HeaderIcon, OnPress: func() { back() }}
		}), core.Dynamic(func(cx *core.Scope) core.Node {
			r := active()
			if largeTitle() {
				if phoneNav(cx) {
					return heading(cx)
				}
				return nil
			}
			return s.chatHeading(cx, r, tabs(), func() string { return s.title(cx, r) })
		})},
		Actions: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			r := active()
			var controls []core.Node
			switch {
			case tabs() && r.kind == routeBots:
				if iphoneNav(cx) {
					controls = append(controls, ui.IconButton{TestID: "bots-artifacts", Icon: lucide.FolderOpen, Label: locales.Artifacts(cx), Size: sizes.Target, IconSize: sizes.HeaderIcon, OnPress: func() { s.selectAction("openArtifacts") }})
				}
				controls = append(controls, ui.IconButton{TestID: "create-bot", Icon: lucide.Plus, Variant: ui.IconButtonFilled, Label: locales.CreateBot(cx), Size: sizes.Target, IconSize: sizes.HeaderIcon, OnPress: func() { s.createBot.Set(true) }})
			case r.kind == routeChat:
				controls = s.chatActions(cx, r, tier())
			default:
				return nil
			}
			return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4}, Children: controls}
		})},
		Content: content,
	}

	if android {
		layout.SidebarActions = []core.Node{ui.IconButton{TestID: "collapse-drawer", Label: locales.MenuToggleSidebar(cx), Icon: lucide.PanelLeftClose, Size: sizes.Target, IconSize: sizes.HeaderIcon, OnPress: toggle}}
	}
	return core.View{
		Style:    ui.FillRest.Merge(core.Style{Direction: core.Row, AlignItems: core.AlignStretch}),
		Children: []core.Node{padRail, core.View{Style: ui.FillRest, Children: []core.Node{layout}}},
	}
}

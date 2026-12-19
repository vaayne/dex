package main

import (
	"cmp"
	"fmt"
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

// sidebarSessionsSection lists the active Bot's Main and live child Sessions
// under the Bots section, so a touch tablet switches Sessions without an
// overlay. The full list stays one tap away under All sessions.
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
	// Touch tablets (iPad) keep a docked sidebar in the HIG 320-360pt band at
	// every width; pointer windows keep the resizable 180-360pt sidebar.
	sidebarMinWidth, sidebarDefaultWidth := core.Points(180), core.Points(240)
	if touch {
		sidebarMinWidth, sidebarDefaultWidth = 320, 320
	}
	value, err := strconv.ParseFloat(savedWidth, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		value = float64(sidebarDefaultWidth)
	}
	width := core.NewSignal(cx, core.Points(max(float64(sidebarMinWidth), min(360, value))))
	sizes := shellSizes(cx)
	dockedOpen := core.NewSignal(cx, touch || savedOpen != "false")
	setDockedOpen := func(next bool) { dockedOpen.Set(next); _ = storage.SetItem(sidebarOpenKey, strconv.FormatBool(next)) }
	drawerOpen := core.NewSignal(cx, false)
	var drawerTrigger *core.Ref

	cx.Effect(func() {
		// A docked sidebar (Desktop, or touch Pad) never also opens the drawer.
		if tier() == tierDesktop || touch && tier() == tierPad {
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
		return tier() == tierPad || tier() == tierDesktop && dockedOpen.Get() || drawerOpen.Get()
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
			if saved, ok := parseNativeRoute(raw); ok && (saved.kind != routeBots || tabs()) {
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
			r.botID = s.defaultBot()
		}
		return r
	}).Get
	if touch {
		cx.Effect(func() {
			r := active()
			if r.kind == routeBots && !tabs() {
				route.Set(nativeRoute{kind: routeChat})
				return
			}
			if path := r.path(); path != "" {
				_ = storage.SetItem(key, path)
			}
		})
	}
	var sessionParent *nativeRoute
	s.recents = newRecentVisits(cx, workspace)
	liveSessions := newLiveSessionsState(cx, s, active, tabs)

	listParent := core.NewSignal(cx, updateListParent(nativeRoute{}, nativeRoute{}, initial, false))
	s.listParent = listParent.Get
	s.activeRoute = active
	setRoute := func(next nativeRoute, globalListEntry bool) {
		previous := active()
		listParent.Set(updateListParent(listParent.GetUntracked(), previous, next, globalListEntry))
		if next == previous {
			return
		}
		s.artifactViewer.close()
		if next.kind == routeSessions && previous.kind != routeSessions {
			sessionParent = &previous
		}
		s.quota.Set(nil)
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
			next = workspaceWebRoute(map[bool]string{true: "/settings", false: "/settings/general"}[tabs()])
		case routeBots:
			if !tabs() {
				next = nativeRoute{kind: routeChat, botID: s.defaultBot()}
			}
		case routeChat, routeSessions, routeBoard, routeTask, routeWeb:
		}
		setRoute(next, next.path() == artifactsPath || next.path() == automationsPath)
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
	parent := func() *nativeRoute {
		r := active()
		p := parentRoute(r, sessionParent, listParent.Get(), s.chatSessionMeta.Get())
		if p != nil || !tabs() {
			return p
		}
		return tabParent(r, listParent.Get())
	}
	s.showTabBar = func() bool {
		return tabs() && parent() == nil && !activeOverlay() && !s.search.Get() && !s.createBot.Get() && !s.switcherOpen.Get() && cx.Env().KeyboardHeight() == 0
	}
	s.showBack = func() bool { return tabs() && (activeOverlay() || parent() != nil) }
	// NSGo dismisses the native preview dialog before dispatching to the shell Back handler.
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

	selectedRoute := func() string {
		r := active()
		if r.kind == routeChat {
			path := r.path()
			if r.sessionID > 0 {
				model := liveSessions.model()
				if slices.ContainsFunc(model.status, func(row activityRow) bool { return row.route() == r }) ||
					slices.ContainsFunc(model.recent, func(row recentRow) bool { return row.route() == r }) {
					return path
				}
			}
			return "/b/" + r.botID
		}
		if r.kind == routeSessions {
			return "/sessions"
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
				return core.View{TestID: "bot-status-" + botID, Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4}, StyleFunc: func() core.Style {
					p := cx.Palette()
					color := p.Accent
					if status == "needs" {
						color = p.Warning
					}
					return core.Style{Background: color}
				}}
			})
			name := cmp.Or(bot.Name, botID)
			sizes := shellSizes(cx)
			rowChildren := []core.Node{
				s.botAvatarNode(botID, sizes.Avatar),
				core.Text{Content: name, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)})},
				dot,
			}
			rowGap := core.Points(10)
			rowMin := core.Points(36)
			if touchPlatform(cx) {
				rowGap = 12
				rowMin = sizes.RowMin
			}
			bots.Items = append(bots.Items, ui.SidebarItem{ID: path, Text: name, Menu: menu, Content: core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: rowGap, FlexGrow: 1, MinWidth: core.Pt(0), MinHeight: core.Pt(rowMin)}, Children: rowChildren,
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
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexGrow: 1, MinWidth: core.Pt(0), MinHeight: core.Pt(rowMin)}, Children: []core.Node{
				ui.Icon(lucide.ListTodo, 16, ui.ColorsOf(cx).Muted), core.Text{Content: locales.TabBoard(cx), MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)})}, badgeNode,
			},
		}}
		automationDot := core.Show{When: anyAutomationFailed, Then: func(*core.Scope) core.Node {
			return dangerDot("sidebar-automations-error", core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4, FlexShrink: core.NoShrink})
		}}
		automationsItem := ui.SidebarItem{ID: automationsPath, TestID: "sidebar-automations", Text: locales.Automations(cx), Content: core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexGrow: 1, MinWidth: core.Pt(0), MinHeight: core.Pt(rowMin)}, Children: []core.Node{
				ui.Icon(lucide.CalendarClock, 16, ui.ColorsOf(cx).Muted), core.Text{Content: locales.Automations(cx), MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)})}, automationDot,
			},
		}}
		artifactsItem := ui.SidebarItem{ID: artifactsPath, TestID: "sidebar-artifacts", Text: locales.Artifacts(cx), Content: core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexGrow: 1, MinWidth: core.Pt(0), MinHeight: core.Pt(rowMin)}, Children: []core.Node{
				ui.Icon(lucide.FolderOpen, 16, ui.ColorsOf(cx).Muted), core.Text{Content: locales.Artifacts(cx), MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)})},
			},
		}}
		integrationsItem := ui.SidebarItem{ID: "/integrations", Text: locales.TabIntegrations(cx), Content: core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexGrow: 1, MinWidth: core.Pt(0), MinHeight: core.Pt(rowMin)}, Children: []core.Node{
				ui.Icon(lucide.Cable, 16, ui.ColorsOf(cx).Muted), core.Text{Content: locales.TabIntegrations(cx), MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)})},
			},
		}}
		sections := []ui.SidebarSection{{Items: []ui.SidebarItem{boardItem, automationsItem, artifactsItem, integrationsItem}}, bots}
		return append(sections, s.sidebarSessionSections(cx, liveSessions.model(), liveSessions.model)...)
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
				s.open(nativeRoute{kind: routeSettingsIndex})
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
				core.Show{When: func() bool { return s.store.providerErrors.Get() > 0 }, Then: func(*core.Scope) core.Node {
					return dangerDot(prefix+"-settings-error", core.Style{Position: core.Absolute, Top: core.Pt(5), Right: core.Pt(5), Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4})
				}},
			},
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
				core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4}, Children: []core.Node{workspaceButton, settingsButton}},
			},
		}}
	}

	// Session subgroup headings are labels, not destinations; the mark-all-read row acts in place.
	chooseSessionPath := func(path string) bool {
		if strings.HasPrefix(path, "session-group:") {
			return true
		}
		if path == "session-action:mark-all-read" {
			model := liveSessions.model()
			keys := make([]sessionKey, 0, len(model.unreadDone))
			for _, row := range model.unreadDone {
				keys = append(keys, row.sessionKey)
			}
			s.markSessionsSeen(cx, keys)
			return true
		}
		return false
	}

	dockedSide := ui.Sidebar{
		TestID:   "desktop-sidebar",
		Selected: selectedRoute,
		OnSelect: func(path string) {
			if chooseSessionPath(path) {
				return
			}
			if next, ok := parseNativeRoute(strings.TrimPrefix(path, "session:")); ok {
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

	railTarget := core.Points(36)
	if touch {
		railTarget = sizes.Target
	}
	railButton := func(testID, label string, selected func() bool, onPress func(), children ...core.Node) core.Node {
		return base.Button{
			TestID:   testID,
			Label:    label,
			Selected: selected,
			OnPress:  func(core.PressEvent) { onPress() },
			Style: core.Style{
				Width:          core.Pt(railTarget),
				Height:         core.Pt(railTarget),
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				CornerRadius:   6,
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
			// Touch Pad docks the full sidebar instead of the icon rail.
			if tier() != tierPad || touch {
				return core.Style{Display: core.DisplayNone}
			}
			// The rail sits beside the shell (see the return below), so its column
			// runs the full window height to the very top; only its content clears
			// the safe area.
			return core.Style{
				Width:       core.Pt(padRailWidth),
				Height:      core.Pct(100),
				FlexShrink:  core.NoShrink,
				Background:  ui.Chrome(cx),
				Borders:     core.Edges{Right: 1},
				BorderColor: cx.Palette().Border,
				AlignItems:  core.AlignCenter,
				Padding:     core.Edges{Top: cx.Env().SafeArea().Top + 8, Bottom: 8},
				Gap:         4,
			}
		},
		Children: []core.Node{
			railButton("open-drawer", locales.MenuToggleSidebar(cx), nil, toggle,
				ui.Icon(lucide.PanelLeft, sizes.HeaderIcon, colors.Text),
				core.Show{When: func() bool { m := liveSessions.model(); return len(m.needs) > 0 }, Then: func(mc *core.Scope) core.Node {
					return core.View{TestID: "menu-needs-badge", Style: core.Style{Position: core.Absolute, Top: core.Pt(5), Right: core.Pt(5), Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4}, StyleFunc: func() core.Style {
						return core.Style{Background: mc.Palette().Colors["warningSolid"]}
					}}
				}},
			),
			railButton("rail-search", locales.Search(cx), nil, func() { s.search.Set(true) }, ui.Icon(lucide.Search, 16, colors.Muted)),
			railButton("rail-board", locales.TabBoard(cx), func() bool { return routeTab(active()) == 1 }, func() { s.open(nativeRoute{kind: routeBoard}) },
				ui.Icon(lucide.ListTodo, 16, colors.Muted),
				core.Show{When: func() bool { return s.store.attentionCount() > 0 }, Then: func(cx *core.Scope) core.Node {
					return core.View{
						Style:     core.Style{Position: core.Absolute, Top: core.Pt(5), Right: core.Pt(5), Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4},
						StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Accent} },
					}
				}},
			),
			railButton("rail-automations", locales.Automations(cx), func() bool { return active().isAutomations() }, func() { s.open(workspaceWebRoute(automationsPath)) },
				ui.Icon(lucide.CalendarClock, 16, colors.Muted),
				core.Show{When: anyAutomationFailed, Then: func(*core.Scope) core.Node {
					return dangerDot("rail-automations-error", core.Style{Position: core.Absolute, Top: core.Pt(5), Right: core.Pt(5), Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4})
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
							children := []core.Node{s.botAvatarNode(botID, 24)}
							if status := s.store.botStatus(bot); status != "" {
								children = append(children, core.View{
									TestID: "rail-bot-status-" + botID,
									Style:  core.Style{Position: core.Absolute, Top: core.Pt(3), Right: core.Pt(3), Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4},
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
						model := liveSessions.model()
						if len(model.needs)+len(model.running)+len(model.unreadDone)+len(model.recent) > 0 {
							items = append(items, railDivider())
						}
						railAvatar := func(testID, label string, route nativeRoute, avatar core.Node) {
							items = append(items, railButton(testID, label, func() bool { return route == active() }, func() { s.open(route) }, avatar))
						}
						for _, row := range model.needs {
							r := row.route()
							_, _, statusLabel := sessionStatus(cx, row.state)
							if row.state == api.SessionActivityStateFailed {
								statusLabel = locales.SessionFailed(cx)
							}
							railAvatar(fmt.Sprintf("rail-session-%s-%d", row.BotID, row.ID), row.title+" · "+statusLabel+" · "+s.botName(cx, row.BotID), r, sessionStatusGlyph(cx, 24, avatarRing("needs"), avatarDot(row, "needs"), false))
						}
						for _, row := range model.running {
							r := row.route()
							_, _, statusLabel := sessionStatus(cx, row.state)
							railAvatar(fmt.Sprintf("rail-session-%s-%d", row.BotID, row.ID), row.title+" · "+statusLabel+" · "+s.botName(cx, row.BotID), r, sessionStatusGlyph(cx, 24, avatarRing("running"), avatarDot(row, "running"), false))
						}
						for _, row := range model.unreadDone {
							r := row.route()
							railAvatar(fmt.Sprintf("rail-session-%s-%d", row.BotID, row.ID), row.title+" · "+locales.SessionUnread(cx)+" · "+s.botName(cx, row.BotID), r, sessionStatusGlyph(cx, 24, avatarRing("unread"), avatarDot(row, "unread"), false))
						}
						for _, visit := range model.recent {
							railAvatar(fmt.Sprintf("rail-session-%s-%d", visit.BotID, visit.ID), visit.Title+" · "+s.botName(cx, visit.BotID), visit.route(), sessionStatusGlyph(cx, 24, "", "", true))
						}
						items = append(items, railDivider(), railButton("rail-sessions", locales.AllSessions(cx), func() bool { return active().kind == routeSessions }, func() { s.open(nativeRoute{kind: routeSessions}) }, ui.Icon(lucide.Activity, 16, colors.Muted)))
						return core.View{Style: core.Style{AlignItems: core.AlignCenter, Gap: 4, Padding: core.Symmetric(4, 0)}, Children: items}
					}),
				},
			},
			railDivider(),
			railButton("rail-workspace", locales.SwitchWorkspace(cx), nil, s.switchWorkspace, ui.Icon(wsIcon, 16, colors.Muted)),
			s.quotaButton("rail", nil, railTarget, nil),
			railButton("rail-settings", locales.TabSettings(cx), func() bool { return routeTab(active()) == 3 }, func() { s.open(nativeRoute{kind: routeSettingsIndex}) },
				ui.Icon(lucide.Settings, 16, colors.Muted),
				core.Show{When: func() bool { return s.store.providerErrors.Get() > 0 }, Then: func(*core.Scope) core.Node {
					return dangerDot("rail-settings-error", core.Style{Position: core.Absolute, Top: core.Pt(5), Right: core.Pt(5), Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4})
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
				OnSelect: func(path string) {
					if chooseSessionPath(path) {
						return
					}
					drawerOpen.Set(false)
					if next, ok := parseNativeRoute(strings.TrimPrefix(path, "session:")); ok {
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

	largeTitle := func() bool {
		if !tabs() {
			return false
		}
		r := active()
		path, _, _ := strings.Cut(r.path(), "?")
		return r.kind == routeBots || r.kind == routeBoard || path == "/integrations" || path == "/settings" || path == "/settings/general"
	}
	content := []core.Node{
		core.Show{When: largeTitle, Then: func(cx *core.Scope) core.Node {
			return core.View{TestID: "route-header", Style: core.Style{Padding: core.Symmetric(4, 20), FlexShrink: core.NoShrink}, Children: []core.Node{
				core.Text{ContentFunc: func() string { return s.title(cx, active()) }, Role: core.RoleHeader, MaxLines: 1, Style: core.Style{FontSize: sizes.TitleLg, FontWeight: sizes.WeightTitle}, StyleFunc: ui.Colored(colors.Text)},
			}}
		}},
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
	content = append(content, s.commandDialog(cx), s.createBotDialog(cx), s.artifactViewer.dialog(cx))
	layout := ui.SidebarShell{
		Variant:      ui.SidebarShellPlain,
		TestID:       "workspace-shell",
		ToggleLabel:  locales.MenuToggleSidebar(cx),
		Open:         func() bool { return (tier() == tierDesktop || touch && tier() == tierPad) && dockedOpen.Get() },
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
			// Phone shows the drawer toggle except on the Bots tab. On Pad the toggle
			// is the first item of the rail itself (see padRail), so it aligns with
			// the rail column instead of floating in the title bar.
			showToggle := tabs() && active().kind != routeBots
			if !showToggle {
				return nil
			}
			return base.Button{
				TestID: "open-drawer", Label: locales.MenuToggleSidebar(menuCx),
				OnPress: func(core.PressEvent) { toggle() },
				Style:   core.Style{Width: core.Pt(sizes.Target), Height: core.Pt(sizes.Target), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Cursor: core.CursorDefault},
				Children: []core.Node{
					ui.Icon(lucide.PanelLeft, sizes.HeaderIcon, colors.Text),
					core.Show{
						When: func() bool { m := liveSessions.model(); return len(m.needs) > 0 },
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
			icon := lucide.ChevronLeft
			if cx.Env().RTL() {
				icon = lucide.ChevronRight
			}
			if r := active(); r.kind == routeChat && r.sessionID == 0 && !activeOverlay() {
				return base.Button{TestID: "mobile-back", Label: locales.TabBots(cx), OnPress: func(core.PressEvent) { back() }, Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, MinHeight: core.Pt(sizes.Target), MinWidth: core.Pt(sizes.Target)}, Children: []core.Node{
					ui.Icon(icon, sizes.HeaderIcon, colors.Accent), core.Text{Content: locales.TabBots(cx), Style: core.Style{FontSize: sizes.Body}, StyleFunc: ui.Colored(colors.Accent)},
				}}
			}
			return ui.IconButton{TestID: "mobile-back", Icon: icon, Label: locales.Back(cx), Size: sizes.Target, IconSize: sizes.HeaderIcon, OnPress: func() { back() }}
		}), core.Dynamic(func(cx *core.Scope) core.Node {
			r := active()
			if largeTitle() {
				return nil
			}
			return s.chatHeading(cx, r, tabs(), func() string { return s.title(cx, r) })
		})},
		Actions: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4},
				Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						r := active()
						if tabs() && r.kind == routeBots {
							create := ui.IconButton{TestID: "create-bot", Icon: lucide.Plus, Variant: ui.IconButtonFilled, Label: locales.CreateBot(cx), Size: sizes.Target, IconSize: sizes.HeaderIcon, OnPress: func() { s.createBot.Set(true) }}
							if iphoneNav(cx) {
								// Artifacts stays reachable from the Bots root without a drawer;
								// Board, Integrations, and Settings are the tab bar.
								artifacts := ui.IconButton{TestID: "bots-artifacts", Icon: lucide.FolderOpen, Label: locales.Artifacts(cx), Size: sizes.Target, IconSize: sizes.HeaderIcon, OnPress: func() { s.open(workspaceWebRoute(artifactsPath)) }}
								return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4}, Children: []core.Node{artifacts, create}}
							}
							return create
						}
						if r.kind != routeChat {
							return nil
						}
						controls := s.chatActions(cx, r, tier(), tier() == tierDesktop)
						if len(controls) == 0 {
							return nil
						}
						divider := core.View{
							Style:     core.Style{Width: core.Pt(1), Height: core.Pt(16), Margin: core.Symmetric(0, 2), FlexShrink: core.NoShrink},
							StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Border} },
						}
						if tabs() {
							controls = append(controls, divider)
						}
						return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4}, Children: controls}
					}),
				},
			},
		},
		Content: content,
	}

	// Pad: the rail is a full-height column beside the shell, so it reaches the
	// window top instead of starting below the title bar. Other tiers hide it.
	return core.View{
		Style:    ui.FillRest.Merge(core.Style{Direction: core.Row, AlignItems: core.AlignStretch}),
		Children: []core.Node{padRail, core.View{Style: ui.FillRest, Children: []core.Node{layout}}},
	}
}

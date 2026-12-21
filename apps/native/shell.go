package main

import (
	"cmp"
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
)

type chatHeaderMeta struct {
	main          bool
	channel       string
	automationID  string
	parentID      int64
	parentBotID   string
	parentBotName string
	parentTitle   string
	parentMain    bool
	parentLoaded  bool
	taskKey       string
	taskTitle     string
	// desktop* mirror the pane's Runner desktop entry (see embeddedDesktop):
	// the Web header owns the same toggle outside embedded panes.
	desktopAvailable  bool
	desktopOpen       bool
	desktopRunnerName string
}

func chatHeaderMetaFromMessage(msg hostMessage) chatHeaderMeta {
	meta := chatHeaderMeta{
		main:          msg.Main != nil && *msg.Main,
		channel:       strings.TrimSpace(msg.Channel),
		parentBotName: strings.TrimSpace(msg.ParentBotName),
		parentTitle:   strings.TrimSpace(msg.ParentTitle),
		parentMain:    msg.ParentMain != nil && *msg.ParentMain,
		parentLoaded:  msg.ParentMain != nil,
	}
	if notificationSegment(msg.AutomationID) {
		meta.automationID = msg.AutomationID
	}
	if notificationSegment(msg.ParentBotID) {
		meta.parentBotID = msg.ParentBotID
	}
	if msg.ParentID > 0 && (msg.ParentBotID == "" || meta.parentBotID != "") {
		meta.parentID = msg.ParentID
	}
	if notificationSegment(msg.TaskKey) && strings.HasPrefix(msg.TaskKey, "T-") {
		meta.taskKey = msg.TaskKey
		meta.taskTitle = strings.TrimSpace(msg.TaskTitle)
	}
	return meta
}

// applyDesktop folds one embeddedDesktop report into the header meta. An
// unavailable report clears the runner so a stale name can never linger.
func (m *chatHeaderMeta) applyDesktop(available, open bool, runnerName string) {
	m.desktopAvailable = available
	m.desktopOpen = available && open
	m.desktopRunnerName = ""
	if available {
		name := strings.TrimSpace(runnerName)
		if runes := []rune(name); len(runes) > 128 {
			name = string(runes[:128])
		}
		m.desktopRunnerName = name
	}
}

func (m chatHeaderMeta) desktopLabel() string {
	if m.desktopRunnerName != "" {
		return "Remote desktop: " + m.desktopRunnerName
	}
	return "Remote desktop"
}

func (m chatHeaderMeta) hasSwitchableParent() bool {
	return !m.main && (m.channel == "" || m.channel == "web") && m.parentID > 0
}

func (m chatHeaderMeta) parentRoute(currentBotID string) nativeRoute {
	parentBot := cmp.Or(m.parentBotID, currentBotID)
	if m.parentMain {
		return nativeRoute{kind: routeChat, botID: parentBot}
	}
	return nativeRoute{kind: routeChat, botID: parentBot, sessionID: m.parentID}
}

type workspaceShell struct {
	navigation                                         *core.Signal[*navigationModel]
	quota                                              *core.Signal[*quotaSummary]
	quotaVisibility                                    func() any
	quotaPending                                       bool
	quotaFocus                                         *core.Ref
	showTabBar, showBack                               func() bool
	botsScroll                                         core.Ref
	ctx                                                context.Context
	openChatArtifacts                                  func(botID, artifactID string, sessionID int64)
	listParent                                         func() nativeRoute
	syncWebRoute                                       func(nativeRoute)
	webOverlayOpen                                     *core.Signal[bool]
	activeRoute                                        func() nativeRoute
	createBot                                          *core.Signal[bool]
	artifactViewer                                     *artifactViewer
	artifactAction                                     viewAction
	chatSessionName                                    *core.Signal[string]
	chatSessionMain                                    *core.Signal[*bool]
	chatSessionMeta                                    *core.Signal[chatHeaderMeta]
	sessionsOpen                                       *core.Signal[bool]
	sessionsQuery                                      *core.Signal[string]
	sessionsFilter                                     *core.Signal[string]
	reload                                             *core.Signal[int]
	awaitingWeb                                        bool
	store                                              *workspaceStore
	client                                             *workspaceClient
	host                                               *workspaceHost
	local                                              *localWorkspace
	notices                                            *nativeNotifications
	open                                               func(nativeRoute)
	search                                             *core.Signal[bool]
	switcherOpen                                       *core.Signal[bool]
	switchWorkspace, authExpired, paneFailed, quickAsk func()
	appearance                                         *core.Signal[core.Appearance]
	setAppearance                                      func(core.Appearance)
	chatWidth                                          *core.Signal[string]
	setChatWidth                                       func(string)
	toggleDesktop                                      func()
}

func (s *workspaceShell) model() navigationModel {
	if s != nil && s.navigation != nil {
		if model := s.navigation.Get(); model != nil {
			return *model
		}
	}
	return navigationModel{}
}

func (s *workspaceShell) openSessionsSheet() {
	if s.sessionsQuery != nil {
		s.sessionsQuery.Set("")
	}
	if s.sessionsFilter != nil {
		s.sessionsFilter.Set("all")
	}
	if s.sessionsOpen != nil {
		s.sessionsOpen.Set(true)
	}
}

func botSubpage(raw string) (botID, section, detail string, ok bool) {
	path, _, _ := strings.Cut(raw, "?")
	rest, found := strings.CutPrefix(path, "/b/")
	if !found {
		return "", "", "", false
	}
	parts := strings.Split(strings.TrimSuffix(rest, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", "", false
	}
	if len(parts) >= 3 {
		detail = parts[2]
	}
	return parts[0], parts[1], detail, true
}

func (s *workspaceShell) title(cx *core.Scope, r nativeRoute) string {
	switch r.kind {
	case routeBots:
		return locales.TabBots(cx)
	case routeBoard:
		return locales.TabBoard(cx)
	case routeSettingsIndex:
		return locales.TabSettings(cx)
	case routeTask:
		return r.taskKey
	case routeSessions:
		return locales.AllSessions(cx)
	case routeChat:
		for _, b := range s.model().Bots {
			if b.ID == r.botID {
				return cmp.Or(b.Name, b.ID)
			}
		}
		return cmp.Or(r.botID, locales.MainChat(cx))
	case routeWeb:
		if r.isArtifacts() {
			return locales.Artifacts(cx)
		}
		if r.isAutomations() {
			return locales.Automations(cx)
		}
		path, _, _ := strings.Cut(r.path(), "?")
		if path == "/integrations" {
			return locales.TabIntegrations(cx)
		}
		if path == "/settings" || !phoneNav(cx) && strings.HasPrefix(path, "/settings/") {
			return locales.TabSettings(cx)
		}
		for _, page := range configurationPages {
			if page.route.path() == path {
				return page.label(cx)
			}
		}
		if _, section, detail, ok := botSubpage(path); ok {
			switch section {
			case "bot":
				return locales.TabSettings(cx)
			case "integrations":
				return locales.TabIntegrations(cx)
			case "channels":
				switch detail {
				case "telegram":
					return "Telegram"
				case "wechat":
					return "WeChat"
				case "feishu":
					return "Feishu / Lark"
				default:
					return locales.Channels(cx)
				}
			case "automations":
				return locales.Automations(cx)
			case "secrets":
				return locales.Secrets(cx)
			}
		}
		return locales.Configuration(cx)
	}
	return ""
}

func (s *workspaceShell) botName(cx *core.Scope, botID string) string {
	for _, b := range s.model().Bots {
		if b.ID == botID {
			return cmp.Or(b.Name, b.ID)
		}
	}
	return cmp.Or(botID, locales.MainChat(cx))
}

type breadcrumbCrumb struct {
	label string
	route nativeRoute
	icon  core.Node
}

func (s *workspaceShell) breadcrumbHeader(cx *core.Scope, crumbs []breadcrumbCrumb, leafTitle func() string, trailing ...core.Node) core.Node {
	colors := ui.ColorsOf(cx)
	crumbButton := func(c breadcrumbCrumb) core.Node {
		var children []core.Node
		if c.icon != nil {
			children = append(children, c.icon)
		}
		children = append(children, core.Text{Content: c.label, MaxLines: 1, Style: ui.TypeTitle, StyleFunc: ui.Colored(colors.Muted)})
		return base.Button{
			Label:   c.label,
			OnPress: func(core.PressEvent) { s.open(c.route) },
			Style:   core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, FlexShrink: core.NoShrink, Padding: core.Symmetric(2, 4), CornerRadius: 6, Cursor: core.CursorDefault},
			StyleFunc: func() core.Style {
				return core.Style{Hover: &core.Style{Background: ui.Alpha(colors.Text(), 0.06)}, FocusVisible: ui.FocusRing(cx, -2)}
			},
			Children: children,
		}
	}
	slash := func() core.Node {
		return core.Text{Content: "/", Style: ui.TypeTitle.Merge(core.Style{FlexShrink: core.NoShrink}), StyleFunc: ui.Colored(colors.Muted)}
	}
	var nodes []core.Node
	for i, c := range crumbs {
		if i > 0 {
			nodes = append(nodes, slash())
		}
		nodes = append(nodes, crumbButton(c))
	}
	leafLines := 1
	leafStyle := ui.TypeTitle.Merge(core.Style{FlexShrink: core.Shrink(1), NumberOfLines: 1, TextOverflow: core.EllipsizeTail})
	if cx.Env().FontScale() > 1.2 {
		leafLines = 0
		leafStyle = ui.TypeTitle.Merge(core.Style{FlexShrink: core.Shrink(1)})
	}
	nodes = append(nodes,
		slash(),
		core.Text{ContentFunc: leafTitle, Role: core.RoleHeader, MaxLines: leafLines,
			Style: leafStyle, StyleFunc: ui.Colored(colors.Text)},
	)
	for _, node := range trailing {
		if node != nil {
			nodes = append(nodes, node)
		}
	}
	return core.View{TestID: "route-header", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), MaxWidth: core.Pct(100)}, Children: nodes}
}

func (s *workspaceShell) botHeaderMenu(cx *core.Scope, botID string, onMain bool, title func() string) core.Node {
	colors := ui.ColorsOf(cx)
	botName := s.botName(cx, botID)
	sizes := shellSizes(cx)
	sheet := title != nil && touchPlatform(cx) && windowLayoutTier(cx.Env().Window()) == tierMobile
	wrap := largeHeaderText(cx) || cx.Env().FontScale() > 1.2
	subtitle := botName
	if title != nil {
		subtitle = title()
	}
	if onMain && sheet {
		subtitle = "Main chat"
	}
	text := ui.TypeTitle.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail})
	if onMain && touchPlatform(cx) && !wrap {
		text.FontSize, text.FontWeight = sizes.Body, sizes.WeightName
	}
	if wrap {
		text = ui.TypeTitle.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})
		text.TextOverflow = 0
	}
	maxLines := 1
	if wrap {
		maxLines = 0
	}
	var maxScale float32
	if androidPlatform(cx) {
		maxScale = 2
	}

	// The workspace sidebar platforms show a compact identity without a
	// switcher: the sidebar already holds every destination.
	if workspaceSidebar(cx) && !sheet {
		var nameNode core.Node
		switch {
		case title == nil:
			nameNode = core.Text{Content: botName, MaxLines: 1, Style: text, StyleFunc: ui.Colored(colors.Muted)}
		case onMain:
			nameNode = core.Text{ContentFunc: title, Role: core.RoleHeader, MaxLines: maxLines, Style: text, StyleFunc: ui.Colored(colors.Text)}
		case wrap:
			nameNode = core.Text{ContentFunc: title, Role: core.RoleHeader, MaxLines: 0, MaxFontSizeMultiplier: maxScale, Style: text, StyleFunc: ui.Colored(colors.Text)}
		default:
			nameNode = core.View{Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{
				core.Text{Content: botName, MaxLines: 1, MaxFontSizeMultiplier: maxScale, Style: ui.TypeTitle.Merge(core.Style{TextOverflow: core.EllipsizeTail}), StyleFunc: ui.Colored(colors.Text)},
				core.Text{ContentFunc: title, MaxLines: maxLines, MaxFontSizeMultiplier: maxScale, Style: ui.TypeCaption.Merge(core.Style{TextOverflow: core.EllipsizeTail}), StyleFunc: ui.Colored(colors.Muted)},
			}}
		}
		return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{s.botAvatarNode(botID, 22), nameNode}}
	}

	labelFunc := func() string {
		if onMain && sheet {
			return botName + ", " + subtitle + ", switch session"
		}
		if onMain && title != nil {
			return title()
		}
		if touchPlatform(cx) && title != nil {
			return botName + ", " + title()
		}
		return botName
	}
	var nameNode core.Node
	if sheet {
		if wrap {
			content := botName
			if !onMain {
				content = subtitle
			}
			nameNode = core.Text{Content: content, Role: core.RoleHeader, MaxLines: 0, MaxFontSizeMultiplier: maxScale, Style: text, StyleFunc: ui.Colored(colors.Text)}
		} else {
			nameNode = core.View{Style: core.Style{Direction: core.Column, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
				core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)}, Children: []core.Node{
					core.Text{Content: botName, MaxLines: 1, MaxFontSizeMultiplier: maxScale, Style: core.Style{FontSize: sizes.Body, FontWeight: sizes.WeightName, TextOverflow: core.EllipsizeTail, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, StyleFunc: ui.Colored(colors.Text)},
					ui.Icon(lucide.ChevronDown, 14, colors.Muted),
				}},
				core.Text{ContentFunc: func() string { return subtitle }, MaxLines: 1, MaxFontSizeMultiplier: maxScale, Style: core.Style{FontSize: sizes.Caption, TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(colors.Muted)},
			}}
		}
	} else {
		switch {
		case onMain && title != nil:
			nameNode = core.Text{ContentFunc: title, Role: core.RoleHeader, MaxLines: maxLines, Style: text, StyleFunc: ui.Colored(colors.Text)}
		case title != nil:
			nameNode = core.View{Style: core.Style{Direction: core.Column, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{
				core.Text{Content: botName, MaxLines: 1, Style: text, StyleFunc: ui.Colored(colors.Text)},
				core.Text{ContentFunc: title, MaxLines: 1, Style: ui.TypeCaption, StyleFunc: ui.Colored(colors.Muted)},
			}}
		default:
			nameNode = core.Text{Content: botName, MaxLines: 1, Style: text, StyleFunc: ui.Colored(colors.Muted)}
		}
	}
	faceStyle := core.Style{
		Direction:    core.Row,
		AlignItems:   core.AlignCenter,
		Gap:          8,
		Padding:      core.Symmetric(2, 6),
		CornerRadius: 6,
		MinWidth:     core.Pt(0),
		FlexShrink:   core.Shrink(1),
	}
	if touchPlatform(cx) {
		faceStyle.MinHeight = core.Pt(sizes.Target)
	}
	if !onMain && !phoneNav(cx) {
		faceStyle.MaxWidth = core.Pt(112)
	}
	face := core.View{
		Style: faceStyle,
		StyleFunc: func() core.Style {
			return core.Style{Hover: &core.Style{Background: ui.Alpha(colors.Text(), 0.06)}}
		},
		Children: []core.Node{
			s.botAvatarNode(botID, 24),
			nameNode,
		},
	}
	if sheet {
		return base.Button{Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), MaxWidth: core.Pct(100)}, TestID: "bot-header-menu", LabelFunc: labelFunc, Children: []core.Node{face}, OnPress: func(core.PressEvent) { s.openSessionsSheet() }}
	}
	triggerStyle := core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), MaxWidth: core.Pct(100)}
	if touchPlatform(cx) {
		triggerStyle.MinWidth = core.Pt(sizes.Target)
		triggerStyle.MinHeight = core.Pt(sizes.Target)
	}
	return ui.Menu{TestID: "bot-header-menu", LabelFunc: labelFunc, Placement: core.PlaceBottom, Align: core.AlignStart,
		Trigger: ui.Button{Style: triggerStyle},
		Face:    face, Children: s.botMenu(cx, botID, onMain)}
}

func (s *workspaceShell) botBreadcrumb(cx *core.Scope, botID string, parents []breadcrumbCrumb, leafTitle func() string, trailing ...core.Node) core.Node {
	colors := ui.ColorsOf(cx)
	crumbButton := func(c breadcrumbCrumb) core.Node {
		var children []core.Node
		if c.icon != nil {
			children = append(children, c.icon)
		}
		children = append(children, core.Text{Content: c.label, MaxLines: 1, Style: ui.TypeTitle, StyleFunc: ui.Colored(colors.Muted)})
		return base.Button{
			Label:   c.label,
			OnPress: func(core.PressEvent) { s.open(c.route) },
			Style:   core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, FlexShrink: core.NoShrink, Padding: core.Symmetric(2, 4), CornerRadius: 6, Cursor: core.CursorDefault},
			StyleFunc: func() core.Style {
				return core.Style{Hover: &core.Style{Background: ui.Alpha(colors.Text(), 0.06)}, FocusVisible: ui.FocusRing(cx, -2)}
			},
			Children: children,
		}
	}
	slash := func() core.Node {
		return core.Text{Content: "/", Style: ui.TypeTitle.Merge(core.Style{FlexShrink: core.NoShrink}), StyleFunc: ui.Colored(colors.Muted)}
	}
	nodes := []core.Node{s.botHeaderMenu(cx, botID, false, nil)}
	for _, c := range parents {
		nodes = append(nodes, slash(), crumbButton(c))
	}
	leafLines := 1
	leafStyle := ui.TypeTitle.Merge(core.Style{FlexShrink: core.Shrink(1), NumberOfLines: 1, TextOverflow: core.EllipsizeTail})
	if cx.Env().FontScale() > 1.2 {
		leafLines = 0
		leafStyle = ui.TypeTitle.Merge(core.Style{FlexShrink: core.Shrink(1)})
	}
	nodes = append(nodes,
		slash(),
		core.Text{ContentFunc: leafTitle, Role: core.RoleHeader, MaxLines: leafLines,
			Style: leafStyle, StyleFunc: ui.Colored(colors.Text)},
	)
	for _, node := range trailing {
		if node != nil {
			nodes = append(nodes, node)
		}
	}
	return core.View{TestID: "route-header", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), MaxWidth: core.Pct(100)}, Children: nodes}
}

func (s *workspaceShell) chatMetaBadge(r nativeRoute) core.Node {
	if s.chatSessionMeta == nil {
		return nil
	}
	return core.Dynamic(func(metaCx *core.Scope) core.Node {
		meta := s.chatSessionMeta.Get()
		colors := ui.ColorsOf(metaCx)
		phone := windowLayoutTier(metaCx.Env().Window()) == tierMobile
		pillStyle := core.Style{
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Gap:          4,
			FlexShrink:   core.NoShrink,
			Height:       core.Pt(20),
			Padding:      core.Symmetric(0, 8),
			CornerRadius: 999,
		}
		pillBg := func() core.Style {
			return core.Style{Background: ui.Alpha(colors.Text(), 0.08)}
		}

		if meta.channel != "" && meta.channel != "web" && meta.channel != "automation" {
			return core.View{
				TestID:    "chat-origin-pill",
				Style:     pillStyle,
				StyleFunc: pillBg,
				Children: []core.Node{
					ui.Icon(lucide.Send, 11, colors.Muted),
					core.Text{
						Content:   meta.channel + " · read-only",
						MaxLines:  1,
						Style:     ui.TypeCaption,
						StyleFunc: ui.Colored(colors.Muted),
					},
				},
			}
		}

		if meta.channel == "automation" {
			pill := core.View{
				TestID:    "chat-origin-pill",
				Style:     pillStyle,
				StyleFunc: pillBg,
				Children: []core.Node{
					ui.Icon(lucide.Clock, 11, colors.Muted),
					core.Text{
						Content:   "Automation",
						MaxLines:  1,
						Style:     ui.TypeCaption,
						StyleFunc: ui.Colored(colors.Muted),
					},
				},
			}
			if meta.automationID == "" {
				return pill
			}
			target := workspaceWebRoute("/b/" + r.botID + "/automations/" + meta.automationID)
			btnStyle := core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				FlexShrink:     core.NoShrink,
				CornerRadius:   999,
				Cursor:         core.CursorDefault,
			}
			if phone {
				target := shellSizes(metaCx).Target
				btnStyle.MinWidth = core.Pt(target)
				btnStyle.MinHeight = core.Pt(target)
			}
			return base.Button{
				TestID:  "chat-automation-link",
				Label:   "Automation",
				OnPress: func(core.PressEvent) { s.open(target) },
				Style:   btnStyle,
				StyleFunc: func() core.Style {
					return core.Style{Hover: &core.Style{Opacity: core.Alpha(0.8)}, FocusVisible: ui.FocusRing(metaCx, -2)}
				},
				Children: []core.Node{pill},
			}
		}

		if meta.hasSwitchableParent() {
			parentTitle := meta.parentTitle
			switch {
			case meta.parentMain:
				parentTitle = "Main"
			case parentTitle != "":
			case meta.parentLoaded:
				parentTitle = "a session"
			default:
				parentTitle = "…"
			}
			display := parentTitle
			label := "Started by " + parentTitle
			if meta.parentBotName != "" {
				display = meta.parentBotName + " · " + parentTitle
				label = "Started by " + parentTitle + " in " + meta.parentBotName
			}
			target := meta.parentRoute(r.botID)
			children := []core.Node{ui.Icon(lucide.GitBranch, 13, colors.Muted)}
			btnStyle := core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				Gap:            4,
				FlexShrink:     core.NoShrink,
				CornerRadius:   6,
				Cursor:         core.CursorDefault,
			}
			if phone {
				target := shellSizes(metaCx).Target
				btnStyle.MinWidth = core.Pt(target)
				btnStyle.Height = core.Pt(target)
			} else {
				btnStyle.Padding = core.Symmetric(4, 6)
				btnStyle.MaxWidth = core.Pt(160)
				children = append(children, core.Text{
					Content:   display,
					MaxLines:  1,
					Style:     ui.TypeCaption.Merge(core.Style{FlexShrink: core.Shrink(1), NumberOfLines: 1, TextOverflow: core.EllipsizeTail}),
					StyleFunc: ui.Colored(colors.Muted),
				})
			}
			return base.Button{
				TestID:  "chat-parent-link",
				Label:   label,
				OnPress: func(core.PressEvent) { s.open(target) },
				Style:   btnStyle,
				StyleFunc: func() core.Style {
					return core.Style{Hover: &core.Style{Background: ui.Alpha(colors.Text(), 0.06)}, FocusVisible: ui.FocusRing(metaCx, -2)}
				},
				Children: children,
			}
		}

		return nil
	})
}

func (s *workspaceShell) chatTaskBadge() core.Node {
	if s.chatSessionMeta == nil {
		return nil
	}
	return core.Dynamic(func(metaCx *core.Scope) core.Node {
		meta := s.chatSessionMeta.Get()
		if meta.main || meta.taskKey == "" {
			return nil
		}
		colors := ui.ColorsOf(metaCx)
		phone := windowLayoutTier(metaCx.Env().Window()) == tierMobile
		pill := core.View{
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          4,
				FlexShrink:   core.NoShrink,
				Height:       core.Pt(20),
				Padding:      core.Symmetric(0, 8),
				CornerRadius: 999,
			},
			StyleFunc: func() core.Style {
				return core.Style{Background: ui.Alpha(colors.Text(), 0.08)}
			},
			Children: []core.Node{
				core.Text{
					Content:   meta.taskKey,
					MaxLines:  1,
					Style:     ui.TypeCaption,
					StyleFunc: ui.Colored(colors.Text),
				},
			},
		}
		btnStyle := core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			FlexShrink:     core.NoShrink,
			CornerRadius:   999,
			Cursor:         core.CursorDefault,
		}
		if phone {
			target := shellSizes(metaCx).Target
			btnStyle.MinWidth = core.Pt(target)
			btnStyle.MinHeight = core.Pt(target)
		}
		label := "Task " + meta.taskKey
		if meta.taskTitle != "" {
			label += ": " + meta.taskTitle
		}
		taskKey := meta.taskKey
		return base.Button{
			TestID:  "chat-task-badge",
			Label:   label,
			OnPress: func(core.PressEvent) { s.open(nativeRoute{kind: routeTask, taskKey: taskKey}) },
			Style:   btnStyle,
			StyleFunc: func() core.Style {
				return core.Style{Hover: &core.Style{Opacity: core.Alpha(0.8)}, FocusVisible: ui.FocusRing(metaCx, -2)}
			},
			Children: []core.Node{pill},
		}
	})
}

func (s *workspaceShell) chatHeading(cx *core.Scope, r nativeRoute, tabs bool, title func() string) core.Node {
	colors := ui.ColorsOf(cx)
	phone := phoneNav(cx)
	if r.kind == routeChat && r.botID != "" {
		main := r.sessionID == 0
		if !main {
			title = func() string {
				name := s.chatSessionName.Get()
				if stackNavigation(cx) && name == "" {
					if row := s.model().session(r.botID, r.sessionID); row != nil {
						return row.Title
					}
				}
				return cmp.Or(name, locales.Sessions(cx))
			}
			if !tabs && !androidPlatform(cx) {
				return s.botBreadcrumb(cx, r.botID, nil, title, s.chatMetaBadge(r), s.chatTaskBadge())
			}
		}
		children := []core.Node{s.botHeaderMenu(cx, r.botID, main, title)}
		if !main && !phone {
			children = append(children, s.chatMetaBadge(r), s.chatTaskBadge())
		}
		if !main && iphoneNav(cx) {
			children = append(children, s.chatMetaBadge(r), s.chatTaskBadge())
		}
		return core.View{TestID: "route-header", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), MaxWidth: core.Pct(100)}, Children: children}
	}
	if stackNavigation(cx) {
		// The navigation stack keeps a single title; the shell Back button
		// already returns to the parent page (Board, Bot, or Chat).
		maxLines := 1
		style := ui.TypeTitle.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), NumberOfLines: 1, TextOverflow: core.EllipsizeTail})
		if cx.Env().FontScale() > 1.2 {
			maxLines = 0
			style = ui.TypeTitle.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})
		}
		headerStyle := core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, MinWidth: core.Pt(0)}
		if iphoneNav(cx) {
			headerStyle.FlexGrow = 1
			headerStyle.JustifyContent = core.JustifyCenter
		}
		return core.View{TestID: "route-header", Style: headerStyle, Children: []core.Node{
			core.Text{ContentFunc: title, Role: core.RoleHeader, MaxLines: maxLines, Style: style, StyleFunc: ui.Colored(colors.Text)},
		}}
	}
	if r.kind == routeTask {
		return s.breadcrumbHeader(cx, []breadcrumbCrumb{{label: locales.TabBoard(cx), route: nativeRoute{kind: routeBoard}}}, title)
	}
	if !tabs && r.isArtifacts() && s.listParent != nil {
		if parent := s.listParent(); parent.kind == routeChat {
			sizes := shellSizes(cx)
			return core.View{TestID: "route-header", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, MinWidth: core.Pt(0)}, Children: []core.Node{
				ui.IconButton{TestID: "artifacts-back-to-chat", Icon: lucide.ArrowLeft, Label: locales.Back(cx), Size: sizes.Target, IconSize: sizes.HeaderIcon, OnPress: func() { s.open(parent) }},
				core.Text{ContentFunc: title, Role: core.RoleHeader, MaxLines: 1, Style: ui.TypeTitle, StyleFunc: ui.Colored(colors.Text)},
			}}
		}
	}
	if r.kind == routeWeb {
		path, _, _ := strings.Cut(r.path(), "?")
		if botID, section, detail, ok := botSubpage(path); ok {
			var parents []breadcrumbCrumb
			switch section {
			case "integrations", "secrets", "channels":
				parents = []breadcrumbCrumb{{label: locales.TabSettings(cx), route: workspaceWebRoute("/b/" + botID + "/bot")}}
			case "automations":
				if detail != "" {
					parents = []breadcrumbCrumb{{label: locales.Automations(cx), route: workspaceWebRoute(automationsPath + "?bot=" + url.QueryEscape(botID))}}
				}
			}
			return s.botBreadcrumb(cx, botID, parents, title)
		}
	}
	lines := 1
	style := ui.TypeTitle.Merge(core.Style{FlexShrink: core.Shrink(1)})
	if cx.Env().FontScale() > 1.2 {
		lines = 0
	}
	return core.View{TestID: "route-header", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, MinWidth: core.Pt(0)}, Children: []core.Node{
		core.Text{ContentFunc: title, Role: core.RoleHeader, MaxLines: lines,
			Style: style, StyleFunc: ui.Colored(colors.Text)},
	}}
}

func (s *workspaceShell) chatActions(cx *core.Scope, r nativeRoute, tier layoutTier, _ bool) []core.Node {
	if r.botID == "" || r.kind != routeChat {
		return nil
	}
	sizes := shellSizes(cx)
	size := sizes.Target
	if tier == tierMobile && !touchPlatform(cx) && size < sizes.RowMin {
		size = sizes.RowMin
	}
	artifacts := s.artifactsPopover(cx, r, size)
	runner := s.runnerDesktopButton(cx, size)
	moreIcon := lucide.Ellipsis
	if androidPlatform(cx) && phoneNav(cx) {
		moreIcon = lucide.EllipsisVertical
	}
	var moreItems []core.Node
	switch {
	case iphoneNav(cx):
		moreItems = append(moreItems,
			ui.MenuItem{Text: locales.NewIsolatedSession(cx), TestID: "bot-menu-new-session", Icon: lucide.SquarePen, OnSelect: func() { s.action(nativeAction{Action: "newSession", BotID: r.botID}) }},
			ui.MenuItem{Text: locales.Artifacts(cx), TestID: "bot-menu-artifacts", Icon: lucide.FolderOpen, OnSelect: func() { s.action(nativeAction{Action: "openArtifacts", BotID: r.botID}) }},
			ui.MenuItem{Text: locales.BotSettings(cx), TestID: "bot-menu-settings", Icon: lucide.Settings, OnSelect: func() { s.action(nativeAction{Action: "openBotSettings", BotID: r.botID}) }},
		)
		if s.chatSessionMeta != nil {
			meta := s.chatSessionMeta.Get()
			if meta.desktopAvailable {
				label := meta.desktopLabel()
				moreItems = append(moreItems, ui.MenuItem{Text: label, TestID: "bot-menu-runner", Icon: lucide.Monitor, OnSelect: func() {
					if s.toggleDesktop != nil {
						s.toggleDesktop()
					}
				}})
			}
		}
	case androidPlatform(cx) && phoneNav(cx):
		moreItems = append(moreItems,
			ui.MenuItem{Text: locales.NewIsolatedSession(cx), TestID: "bot-menu-new-session", Icon: lucide.SquarePen, OnSelect: func() { s.action(nativeAction{Action: "newSession", BotID: r.botID}) }},
			ui.MenuItem{Text: locales.BotSettings(cx), TestID: "bot-menu-settings", Icon: lucide.Settings, OnSelect: func() { s.action(nativeAction{Action: "openBotSettings", BotID: r.botID}) }},
		)
	default:
		moreItems = s.botMenu(cx, r.botID, r.sessionID == 0)
	}
	more := ui.Menu{TestID: "chat-more", Label: locales.SessionActions(cx), Placement: core.PlaceBottom, Align: core.AlignEnd,
		Trigger:  ui.Button{Icon: moreIcon, IconSize: sizes.HeaderIcon, Label: locales.SessionActions(cx), Variant: ui.ButtonGhost, Style: core.Style{Width: core.Pt(size), Height: core.Pt(size)}},
		Children: moreItems}
	var controls []core.Node
	if iphoneNav(cx) {
		controls = []core.Node{more}
	} else {
		controls = []core.Node{artifacts, runner}
		if tier == tierDesktop && !androidPlatform(cx) && s.chatWidth != nil && s.setChatWidth != nil {
			controls = append(controls, core.Dynamic(func(btnCx *core.Scope) core.Node {
				wide := s.chatWidth.Get() == chatWidthWide
				icon := lucide.Maximize2
				label := locales.ChatWidthWide(btnCx)
				if wide {
					icon = lucide.Minimize2
					label = locales.ChatWidthCentered(btnCx)
				}
				return ui.IconButton{
					TestID:   "toggle-chat-width",
					Label:    label,
					Icon:     icon,
					Size:     size,
					IconSize: sizes.HeaderIcon,
					OnPress: func() {
						if s.chatWidth.GetUntracked() == chatWidthWide {
							s.setChatWidth(chatWidthCentered)
						} else {
							s.setChatWidth(chatWidthWide)
						}
					},
				}
			}))
		}
		controls = append(controls, more)
	}
	return controls
}

// runnerDesktopButton is the session-level Remote desktop entry. It mirrors
// the Web header toggle: the pane owns the panel and reports availability
// and open state; pressing sends the toggle back to the pane.
func (s *workspaceShell) runnerDesktopButton(_ *core.Scope, size core.Points) core.Node {
	if s.chatSessionMeta == nil {
		return nil
	}
	return core.Dynamic(func(btnCx *core.Scope) core.Node {
		meta := s.chatSessionMeta.Get()
		if !meta.desktopAvailable {
			return nil
		}
		sizes := shellSizes(btnCx)
		label := meta.desktopLabel()
		return ui.IconButton{
			TestID:   "toggle-runner-desktop",
			Label:    label,
			Tooltip:  func() string { return label },
			Icon:     lucide.Monitor,
			Size:     size,
			IconSize: sizes.HeaderIcon,
			Selected: func() bool { return s.chatSessionMeta.GetUntracked().desktopOpen },
			OnPress: func() {
				if s.toggleDesktop != nil {
					s.toggleDesktop()
				}
			},
		}
	})
}

func artifactsRoutePath(botID, artifactID string, sessionID int64) string {
	q := url.Values{}
	if botID != "" {
		q.Set("bot", botID)
	}
	if artifactID != "" {
		q.Set("artifact", artifactID)
	}
	if sessionID > 0 {
		q.Set("session", strconv.FormatInt(sessionID, 10))
	}
	return artifactsURL(q)
}

func (s *workspaceShell) artifactsPopover(cx *core.Scope, r nativeRoute, size core.Points) core.Node {
	botID := r.botID
	open := core.NewSignal(cx, false)
	colors := ui.ColorsOf(cx)
	target := shellSizes(cx).Target
	items := func() []navigationArtifact {
		model := s.model()
		if model.CurrentBotID != botID {
			return nil
		}
		return model.Artifacts
	}
	return base.Popover{
		TestID:       "open-artifacts",
		Open:         open.Get,
		OnOpenChange: func(v bool, _ base.Reason) { open.Set(v) },
		Placement:    core.PlaceBottom,
		Align:        core.AlignEnd,
		Offset:       4,
		Margin:       8,
		LabelFunc: func() string {
			if len(items()) > 0 {
				return locales.SessionArtifacts(cx) + ", " + strconv.Itoa(len(items()))
			}
			return locales.SessionArtifacts(cx)
		},
		Style: core.Style{CornerRadius: 6, Cursor: core.CursorDefault},
		StyleFunc: func() core.Style {
			return core.Style{FocusVisible: ui.FocusRing(cx, -2)}
		},
		Trigger: core.View{
			Style: core.Style{
				Direction:      core.Row,
				MinWidth:       core.Pt(size),
				Height:         core.Pt(size),
				Padding:        core.Symmetric(0, 8),
				Gap:            4,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				CornerRadius:   6,
			},
			StyleFunc: func() core.Style {
				return core.Style{Hover: &core.Style{Background: ui.Alpha(colors.Text(), 0.08)}}
			},
			Children: []core.Node{
				ui.Icon(lucide.FolderOpen, shellSizes(cx).HeaderIcon, colors.Muted),
				core.Show{
					When: func() bool {
						return len(items()) > 0
					},
					Then: func(*core.Scope) core.Node {
						return core.Text{
							ContentFunc: func() string {
								if len(items()) > 0 {
									return strconv.Itoa(len(items()))
								}
								return ""
							},
							MaxLines:  1,
							Style:     ui.TypeCaption,
							StyleFunc: ui.Colored(colors.Muted),
						}
					},
				},
			},
		},
		PopupStyle: core.Style{Padding: core.All(0), Gap: 0, Width: core.Pt(288), MaxWidth: core.Pt(320)},
		PopupStyleFunc: func() core.Style {
			return ui.FinOf(cx).Menu().Over(core.Style{CornerRadius: ui.RadiusCard, BorderWidth: 1, Color: colors.Text()})
		},
		Children: []core.Node{
			core.View{
				TestID: "artifacts-popover",
				Style:  core.Style{Direction: core.Column},
				Children: []core.Node{
					core.Dynamic(func(inner *core.Scope) core.Node {
						var rows []core.Node
						for _, item := range items() {
							versionLabel := "v" + strconv.Itoa(item.Version)
							titleNodes := []core.Node{
								core.Text{Content: item.Name, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{NumberOfLines: 1, TextOverflow: core.EllipsizeTail}), StyleFunc: ui.Colored(colors.Text)},
							}
							if item.BotID != botID || item.SessionID != s.model().CurrentSessionID {
								source := "Session #" + strconv.FormatInt(item.SessionID, 10)
								titleNodes = append(titleNodes, core.Text{Content: "from " + source, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{NumberOfLines: 1, TextOverflow: core.EllipsizeTail}), StyleFunc: ui.Colored(colors.Muted)})
							}
							rows = append(rows, base.Button{
								Label: item.Name,
								OnPress: func(core.PressEvent) {
									open.Set(false)
									s.openChatArtifacts("", item.ID, item.SessionID)
								},
								Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Symmetric(8, 8), CornerRadius: 6, MinHeight: core.Pt(target), Cursor: core.CursorDefault},
								StyleFunc: func() core.Style {
									return core.Style{Hover: &core.Style{Background: ui.Alpha(colors.Text(), 0.06)}, FocusVisible: ui.FocusRing(inner, -2)}
								},
								Children: []core.Node{
									ui.Icon(lucide.FileText, 14, colors.Muted),
									core.View{Style: core.Style{Direction: core.Column, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: titleNodes},
									core.Text{Content: versionLabel, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{FlexShrink: core.NoShrink}), StyleFunc: ui.Colored(colors.Muted)},
									ui.Icon(lucide.ChevronRight, 13, colors.Muted),
								},
							})
						}
						var body core.Node
						if len(rows) == 0 {
							body = core.View{Style: core.Style{Padding: core.Symmetric(16, 12), AlignItems: core.AlignCenter}, Children: []core.Node{
								core.Text{Content: locales.NoSessionArtifacts(inner), Style: ui.TypeCaption, StyleFunc: ui.Colored(colors.Muted)},
							}}
						} else if len(rows) > 0 {
							body = core.Scroll{Style: core.Style{MaxHeight: core.Pt(260)}, Children: []core.Node{
								core.View{Style: core.Style{Padding: core.All(6), Gap: 2}, Children: rows},
							}}
						}
						countText := strconv.Itoa(len(items()))
						return core.View{Children: []core.Node{
							core.View{
								Style:     core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Padding: core.Symmetric(8, 12), Borders: core.Edges{Bottom: 1}},
								StyleFunc: func() core.Style { return core.Style{BorderColor: inner.Palette().Border} },
								Children: []core.Node{
									core.Text{Content: locales.SessionArtifacts(inner), MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{FontWeight: ui.Semibold, FlexShrink: core.Shrink(1)}), StyleFunc: ui.Colored(colors.Text)},
									core.Text{Content: countText, Style: ui.TypeCaption, StyleFunc: ui.Colored(colors.Muted)},
								},
							},

							body,
						}}
					}),
					core.View{
						Style:     core.Style{Borders: core.Edges{Top: 1}, Padding: core.Symmetric(4, 6)},
						StyleFunc: func() core.Style { return core.Style{BorderColor: cx.Palette().Border} },
						Children: []core.Node{
							base.Button{
								TestID: "all-artifacts",
								Label:  locales.AllArtifacts(cx),
								OnPress: func(core.PressEvent) {
									open.Set(false)
									s.action(nativeAction{Action: "openArtifacts", BotID: botID})
								},
								Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Padding: core.Symmetric(8, 8), CornerRadius: 6, MinHeight: core.Pt(target), Cursor: core.CursorDefault},
								StyleFunc: func() core.Style {
									return core.Style{Hover: &core.Style{Background: ui.Alpha(colors.Text(), 0.06)}, FocusVisible: ui.FocusRing(cx, -2)}
								},
								Children: []core.Node{
									core.Text{Content: locales.AllArtifacts(cx), Style: ui.TypeCaption.Merge(core.Style{FontWeight: ui.Medium}), StyleFunc: ui.Colored(colors.Accent)},
									ui.Icon(lucide.ChevronRight, 13, colors.Accent),
								},
							},
						},
					},
				},
			},
		},
	}
}

func (s *workspaceShell) workspaceLabel(cx *core.Scope, full bool) string {
	if s.client.local != nil {
		return locales.LocalWorkspace(cx)
	}
	if !full {
		if u, err := url.Parse(s.client.origin); err == nil {
			return u.Hostname()
		}
	}
	return s.client.origin
}

func (s *workspaceShell) defaultBot() string {
	first := ""
	for _, bot := range s.model().Bots {
		if bot.ID == "default" {
			return bot.ID
		}
		if first == "" && notificationSegment(bot.ID) {
			first = bot.ID
		}
	}
	return first
}

func (s *workspaceShell) routeShares() {
	if len(s.host.shares) == 0 {
		return
	}
	active := s.activeRoute()
	bot := active.botID
	if bot == "" {
		if rest, ok := strings.CutPrefix(active.path(), "/b/"); ok {
			bot, _, _ = strings.Cut(rest, "/")
		}
	}
	if !notificationSegment(bot) {
		bot = s.defaultBot()
	}
	if bot == "" {
		return
	}
	var navigate bool
	for i := range s.host.shares {
		if s.host.shares[i].BotID == "" {
			s.host.shares[i].BotID = bot
			navigate = true
		}
	}
	if next := (nativeRoute{kind: routeChat, botID: bot}); navigate && active != next {
		s.open(next)
	}
	s.deliverShares()
}

func (s *workspaceShell) deliverShares() {
	h := s.host
	if !h.ready || h.send == nil {
		return
	}
	for len(h.shares) > 0 && h.shares[0].BotID != "" {
		h.send("dex-native-share", h.shares[0])
		h.shares[0] = sharedDraft{}
		h.shares = h.shares[1:]
	}
}

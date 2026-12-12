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
	"github.com/recally-io/dex/internal/api"
)

type workspaceShell struct {
	openChatArtifacts                                  func(artifactID string, sessionID int64)
	artifactsParent                                    func() nativeRoute
	syncWebRoute                                       func(nativeRoute)
	webOverlayOpen                                     *core.Signal[bool]
	activeRoute                                        func() nativeRoute
	createBot                                          *core.Signal[bool]
	artifactViewer                                     *artifactViewer
	artifactAction                                     viewAction
	chatSessionName                                    *core.Signal[string]
	chatSessionMain                                    *core.Signal[*bool]
	recents                                            recentVisits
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
		for _, b := range s.store.bots.Get() {
			if b.ID == r.botID {
				return cmp.Or(b.Name, b.ID)
			}
		}
		return cmp.Or(r.botID, locales.MainChat(cx))
	case routeWeb:
		if r.isArtifacts() {
			return locales.Artifacts(cx)
		}
		path, _, _ := strings.Cut(r.path(), "?")
		if path == "/integrations" {
			return locales.TabIntegrations(cx)
		}
		if strings.HasPrefix(path, "/board/results/") {
			return "Update"
		}
		if strings.HasPrefix(path, "/settings/") {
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
	for _, b := range s.store.bots.Get() {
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

func (s *workspaceShell) breadcrumbHeader(cx *core.Scope, crumbs []breadcrumbCrumb, leafTitle func() string) core.Node {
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
	nodes = append(nodes,
		slash(),
		core.Text{ContentFunc: leafTitle, Role: core.RoleHeader, MaxLines: 1,
			Style: ui.TypeTitle.Merge(core.Style{FlexShrink: core.Shrink(1), NumberOfLines: 1, TextOverflow: core.EllipsizeTail}), StyleFunc: ui.Colored(colors.Text)},
	)
	return core.View{TestID: "route-header", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, MinWidth: core.Pt(0)}, Children: nodes}
}

func (s *workspaceShell) botBreadcrumb(cx *core.Scope, botID string, parents []breadcrumbCrumb, leafTitle func() string) core.Node {
	botName := s.botName(cx, botID)
	crumbs := make([]breadcrumbCrumb, 0, 1+len(parents))
	crumbs = append(crumbs, breadcrumbCrumb{
		label: botName,
		route: nativeRoute{kind: routeChat, botID: botID},
		icon:  botAvatar(botID, botName, 22),
	})
	crumbs = append(crumbs, parents...)
	return s.breadcrumbHeader(cx, crumbs, leafTitle)
}

func (s *workspaceShell) chatHeading(cx *core.Scope, r nativeRoute, title func() string) core.Node {
	colors := ui.ColorsOf(cx)
	if r.kind == routeChat && r.botID != "" {
		if r.sessionID > 0 {
			leafTitle := func() string {
				return cmp.Or(s.chatSessionName.Get(), locales.Sessions(cx))
			}
			return s.botBreadcrumb(cx, r.botID, nil, leafTitle)
		}
		botName := s.botName(cx, r.botID)
		return core.View{TestID: "route-header", Style: core.Style{MinWidth: core.Pt(0)}, Children: []core.Node{
			base.Button{Label: botName, OnPress: func(core.PressEvent) { s.open(nativeRoute{kind: routeChat, botID: r.botID}) },
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, MinWidth: core.Pt(0)}, Children: []core.Node{
					botAvatar(r.botID, botName, 22),
					core.Text{ContentFunc: title, Role: core.RoleHeader, MaxLines: 1,
						Style: ui.TypeTitle.Merge(core.Style{FlexShrink: core.Shrink(1), NumberOfLines: 1, TextOverflow: core.EllipsizeTail}), StyleFunc: ui.Colored(colors.Text)},
				}},
		}}
	}
	if r.kind == routeTask {
		return s.breadcrumbHeader(cx, []breadcrumbCrumb{{label: locales.TabBoard(cx), route: nativeRoute{kind: routeBoard}}}, title)
	}
	if r.isArtifacts() && s.artifactsParent != nil {
		if parent := s.artifactsParent(); parent.kind == routeChat {
			return core.View{TestID: "route-header", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, MinWidth: core.Pt(0)}, Children: []core.Node{
				ui.IconButton{TestID: "artifacts-back-to-chat", Icon: lucide.ArrowLeft, Label: locales.Back(cx), Size: 44, IconSize: 16, OnPress: func() { s.open(parent) }},
				core.Text{ContentFunc: title, Role: core.RoleHeader, MaxLines: 1, Style: ui.TypeTitle, StyleFunc: ui.Colored(colors.Text)},
			}}
		}
	}
	if r.kind == routeWeb {
		path, _, _ := strings.Cut(r.path(), "?")
		if strings.HasPrefix(path, "/board/results/") {
			return s.breadcrumbHeader(cx, []breadcrumbCrumb{{label: locales.TabBoard(cx), route: nativeRoute{kind: routeBoard}}}, title)
		}
		if botID, section, detail, ok := botSubpage(path); ok {
			var parents []breadcrumbCrumb
			switch section {
			case "integrations", "secrets", "channels":
				parents = []breadcrumbCrumb{{label: locales.TabSettings(cx), route: workspaceWebRoute("/b/" + botID + "/bot")}}
			case "automations":
				if detail != "" {
					parents = []breadcrumbCrumb{{label: locales.Automations(cx), route: workspaceWebRoute("/b/" + botID + "/automations")}}
				}
			}
			return s.botBreadcrumb(cx, botID, parents, title)
		}
	}
	return core.View{TestID: "route-header", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, MinWidth: core.Pt(0)}, Children: []core.Node{
		core.Text{ContentFunc: title, Role: core.RoleHeader, MaxLines: 1,
			Style: ui.TypeTitle.Merge(core.Style{FlexShrink: core.Shrink(1)}), StyleFunc: ui.Colored(colors.Text)},
	}}
}

func (s *workspaceShell) chatActions(cx *core.Scope, r nativeRoute, tier layoutTier, showWidth bool) []core.Node {
	if r.botID == "" {
		return nil
	}
	colors := ui.ColorsOf(cx)
	size := core.Points(32)
	if tier == tierMobile {
		size = 44
	}
	failed := func() bool {
		for _, bot := range s.store.bots.Get() {
			if bot.ID == r.botID {
				return bot.Activity != nil && bot.Activity.AutomationFailed
			}
		}
		return false
	}
	link := func(segment string) func() {
		return func() { s.open(workspaceWebRoute("/b/" + r.botID + "/" + segment)) }
	}
	label := func() string {
		if failed() {
			return locales.Automations(cx) + " · Latest run failed"
		}
		return locales.Automations(cx)
	}
	items := []core.Node{
		ui.MenuItem{TestID: "open-automations", TextFunc: label, Icon: lucide.CalendarClock, OnSelect: link("automations")},
		ui.MenuItem{TestID: "open-bot-settings", Text: locales.BotSettings(cx), Icon: lucide.Settings, OnSelect: link("bot")},
	}
	if showWidth && s.chatWidth != nil && s.setChatWidth != nil {
		items = append(items, ui.MenuItem{TestID: "toggle-chat-width", Text: "Wide reading width", Checked: func() bool { return s.chatWidth.Get() == chatWidthWide }, OnSelect: func() {
			if s.chatWidth.GetUntracked() == chatWidthWide {
				s.setChatWidth(chatWidthCentered)
			} else {
				s.setChatWidth(chatWidthWide)
			}
		}})
	}
	dims := core.Style{Width: core.Pt(size), Height: core.Pt(size)}
	actions := []core.Node{
		ui.IconButton{TestID: "new-isolated-session", Label: locales.NewIsolatedSession(cx), Icon: lucide.MessageCircleDashed, Size: size, IconSize: 16, OnPress: func() { s.newIsolatedSession(cx, r) }},
	}
	if r.kind == routeChat {
		actions = append(actions, s.artifactsPopover(cx, r, size))
	}
	return append(actions, ui.Menu{TestID: "bot-menu", Label: "Bot menu", Align: core.AlignEnd, Trigger: ui.Button{Variant: ui.ButtonGhost, Style: dims}, Face: core.View{
		Style:    dims.Merge(core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}),
		Children: []core.Node{ui.Icon(lucide.Ellipsis, 16, colors.Text), core.Show{When: failed, Then: func(*core.Scope) core.Node { return activityDot(colors.Danger) }}},
	}, Children: items})
}

type sessionArtifactsSnapshot struct {
	sessionID int64
	artifacts []api.Artifact
}

func artifactsRoutePath(artifactID string, sessionID int64) string {
	q := url.Values{}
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
	return base.Popover{
		TestID:       "open-artifacts",
		Open:         open.Get,
		OnOpenChange: func(v bool, _ base.Reason) { open.Set(v) },
		Placement:    core.PlaceBottom,
		Align:        core.AlignEnd,
		Offset:       4,
		Margin:       8,
		Label:        locales.Artifacts(cx),
		Style:        core.Style{CornerRadius: 8, Cursor: core.CursorDefault},
		StyleFunc: func() core.Style {
			return core.Style{FocusVisible: ui.FocusRing(cx, -2)}
		},
		Trigger: core.View{
			Style: core.Style{
				Width:          core.Pt(size),
				Height:         core.Pt(size),
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				CornerRadius:   8,
			},
			StyleFunc: func() core.Style {
				return core.Style{Hover: &core.Style{Background: ui.Alpha(colors.Text(), 0.08)}}
			},
			Children: []core.Node{ui.Icon(lucide.FolderOpen, 16, colors.Text)},
		},
		PopupStyle: core.Style{Padding: core.All(0), Gap: 0, Width: core.Pt(290), MaxWidth: core.Pt(320)},
		PopupStyleFunc: func() core.Style {
			return ui.FinOf(cx).Menu().Over(core.Style{CornerRadius: ui.RadiusCard, BorderWidth: 1, Color: colors.Text()})
		},
		Children: []core.Node{
			core.Dynamic(func(popCx *core.Scope) core.Node {
				list := watchView(popCx, s, "artifacts", func(ctx context.Context) (sessionArtifactsSnapshot, error) {
					sid := r.sessionID
					if sid == 0 {
						mainSess, err := s.client.GetMainSession(ctx, botID)
						if err != nil {
							return sessionArtifactsSnapshot{}, err
						}
						sid = mainSess.Id
					}
					path := "/api/artifacts?botId=" + url.QueryEscape(botID) + "&sessionId=" + strconv.FormatInt(sid, 10)
					resp, err := loadJSON[api.ListArtifacts200JSONResponse](ctx, s.client, path)
					if err != nil {
						return sessionArtifactsSnapshot{}, err
					}
					return sessionArtifactsSnapshot{sessionID: sid, artifacts: resp.Artifacts}, nil
				})
				currentSessionID := func() int64 {
					if snap := list.value.GetUntracked(); snap != nil && snap.sessionID > 0 {
						return snap.sessionID
					}
					return r.sessionID
				}
				return core.View{
					TestID: "artifacts-popover",
					Style:  core.Style{Direction: core.Column},
					Children: []core.Node{
						core.Dynamic(func(inner *core.Scope) core.Node {
							snap := list.value.Get()
							var items []api.Artifact
							sid := r.sessionID
							if snap != nil {
								items = snap.artifacts
								if snap.sessionID > 0 {
									sid = snap.sessionID
								}
							}
							var rows []core.Node
							for _, item := range items {
								artifactID := item.Id
								versionLabel := "v" + strconv.Itoa(item.Version)
								rows = append(rows, base.Button{
									Label: item.Name,
									OnPress: func(core.PressEvent) {
										open.Set(false)
										s.openChatArtifacts(artifactID, sid)
									},
									Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Symmetric(8, 8), CornerRadius: 6, Cursor: core.CursorDefault},
									StyleFunc: func() core.Style {
										return core.Style{Hover: &core.Style{Background: ui.Alpha(colors.Text(), 0.06)}, FocusVisible: ui.FocusRing(inner, -2)}
									},
									Children: []core.Node{
										ui.Icon(lucide.FileText, 14, colors.Muted),
										core.Text{Content: item.Name, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), NumberOfLines: 1, TextOverflow: core.EllipsizeTail}), StyleFunc: ui.Colored(colors.Text)},
										core.Text{Content: versionLabel, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{FlexShrink: core.NoShrink}), StyleFunc: ui.Colored(colors.Muted)},
										ui.Icon(lucide.ChevronRight, 13, colors.Muted),
									},
								})
							}
							var body core.Node
							if snap != nil && len(rows) == 0 {
								body = core.View{Style: core.Style{Padding: core.Symmetric(16, 12), AlignItems: core.AlignCenter}, Children: []core.Node{
									core.Text{Content: locales.NoSessionArtifacts(inner), Style: ui.TypeCaption, StyleFunc: ui.Colored(colors.Muted)},
								}}
							} else if len(rows) > 0 {
								body = core.Scroll{Style: core.Style{MaxHeight: core.Pt(260)}, Children: []core.Node{
									core.View{Style: core.Style{Padding: core.All(6), Gap: 2}, Children: rows},
								}}
							}
							countText := ""
							if snap != nil {
								countText = strconv.Itoa(len(items))
							}
							return core.View{Children: []core.Node{
								core.View{
									Style:     core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Padding: core.Symmetric(10, 12), Borders: core.Edges{Bottom: 1}},
									StyleFunc: func() core.Style { return core.Style{BorderColor: inner.Palette().Border} },
									Children: []core.Node{
										core.Text{Content: locales.SessionArtifacts(inner), MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{FontWeight: ui.Semibold, FlexShrink: core.Shrink(1)}), StyleFunc: ui.Colored(colors.Text)},
										core.Text{Content: countText, Style: ui.TypeCaption, StyleFunc: ui.Colored(colors.Muted)},
									},
								},
								list.feedback(inner),
								body,
							}}
						}),
						core.View{
							Style:     core.Style{Borders: core.Edges{Top: 1}, Padding: core.Symmetric(4, 6)},
							StyleFunc: func() core.Style { return core.Style{BorderColor: popCx.Palette().Border} },
							Children: []core.Node{
								base.Button{
									TestID: "all-artifacts",
									Label:  locales.AllArtifacts(popCx),
									OnPress: func(core.PressEvent) {
										open.Set(false)
										s.openChatArtifacts("", currentSessionID())
									},
									Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Padding: core.Symmetric(8, 8), CornerRadius: 6, Cursor: core.CursorDefault},
									StyleFunc: func() core.Style {
										return core.Style{Hover: &core.Style{Background: ui.Alpha(colors.Text(), 0.06)}, FocusVisible: ui.FocusRing(popCx, -2)}
									},
									Children: []core.Node{
										core.Text{Content: locales.AllArtifacts(popCx), Style: ui.TypeCaption.Merge(core.Style{FontWeight: ui.Medium}), StyleFunc: ui.Colored(colors.Accent)},
										ui.Icon(lucide.ChevronRight, 13, colors.Accent),
									},
								},
							},
						},
					},
				}
			}),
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
	for _, bot := range s.store.bots.Get() {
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

func routeForQuestion(session api.BoardAttentionSession) nativeRoute {
	r := nativeRoute{kind: routeChat, botID: session.BotId}
	if !session.Main {
		r.sessionID = session.Id
	}
	return r
}

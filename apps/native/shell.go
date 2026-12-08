package main

import (
	"cmp"
	"net/url"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

type workspaceShell struct {
	syncWebRoute                                                        func(nativeRoute)
	showTabBar                                                          func() bool
	webOverlayOpen                                                      *core.Signal[bool]
	activeRoute                                                         func() nativeRoute
	createBot                                                           *core.Signal[bool]
	artifactAction                                                      viewAction
	artifactsBot, chatSessionName                                       *core.Signal[string]
	store                                                               *workspaceStore
	client                                                              *workspaceClient
	host                                                                *workspaceHost
	local                                                               *localWorkspace
	notices                                                             *nativeNotifications
	open                                                                func(nativeRoute)
	search                                                              *core.Signal[bool]
	switchWorkspace, forgetWorkspace, authExpired, paneFailed, quickAsk func()
	appearance                                                          *core.Signal[core.Appearance]
	setAppearance                                                       func(core.Appearance)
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
		return locales.Sessions(cx)
	case routeChat:
		for _, b := range s.store.bots.Get() {
			if b.ID == r.botID {
				return cmp.Or(b.Name, b.ID)
			}
		}
		return cmp.Or(r.botID, locales.MainChat(cx))
	case routeWeb:
		path, _, _ := strings.Cut(r.path(), "?")
		if path == "/integrations" {
			return locales.TabIntegrations(cx)
		}
		for _, page := range configurationPages {
			if page.route.path() == path {
				return page.label(cx)
			}
		}
		return locales.Configuration(cx)
	}
	return ""
}

func (s *workspaceShell) chatHeading(cx *core.Scope, r nativeRoute, title func() string) core.Node {
	children := []core.Node{core.Text{ContentFunc: title, Role: core.RoleHeader, MaxLines: 1,
		Style: ui.TypeTitle.Merge(core.Style{FlexShrink: core.Shrink(1)}), StyleFunc: ui.Colored(ui.ColorsOf(cx).Text)}}
	if r.kind == routeChat && r.botID != "" {
		children = append([]core.Node{botAvatar(r.botID, s.title(cx, r), 22)}, children...)
	}
	return core.View{TestID: "route-header", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, MinWidth: core.Pt(0)}, Children: children}
}

func (s *workspaceShell) chatActions(cx *core.Scope, r nativeRoute, compact bool) []core.Node {
	botID := r.botID
	if botID == "" {
		return nil
	}
	sessions := ui.Button{TestID: "open-sessions", Label: locales.Sessions(cx), Icon: lucide.MessagesSquare, Variant: ui.ButtonGhost,
		OnPress: func() { s.open(nativeRoute{kind: routeSessions, botID: botID}) }}
	if !compact {
		sessions.TextFunc = func() string { return cmp.Or(s.chatLabel(cx, r), locales.Sessions(cx)) }
		sessions.TextStyle = core.Style{MaxWidth: core.Pt(180), NumberOfLines: 1, TextOverflow: core.EllipsizeTail}
	}
	return []core.Node{sessions,
		ui.Button{Label: locales.Artifacts(cx), Icon: lucide.FolderOpen, Variant: ui.ButtonGhost, OnPress: func() { s.artifactsBot.Set(botID) }},
		s.botMenu(cx, botID),
	}
}

func (s *workspaceShell) chatLabel(cx *core.Scope, r nativeRoute) string {
	if r.sessionID == 0 {
		return locales.MainChat(cx)
	}
	return s.chatSessionName.Get()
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

func (s *workspaceShell) page(cx *core.Scope, route nativeRoute) core.Node {
	switch route.kind {
	case routeBots:
		return s.bots()
	case routeSessions:
		return s.sessions(cx, route.botID)
	case routeSettingsIndex:
		return s.settings(cx)
	case routeChat, routeBoard, routeTask, routeWeb:
		return nil
	}
	return nil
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

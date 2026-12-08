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
	scope                                                               *core.Scope
	activeRoute                                                         func() nativeRoute
	createBot                                                           *core.Signal[bool]
	chatDrafts                                                          map[nativeRoute]*chatDraft
	sharedTick                                                          *core.Signal[int]
	webSelection                                                        *core.Signal[uint64]
	artifactAction                                                      viewAction
	artifactsBot, chatSessionName                                       *core.Signal[string]
	shareBot                                                            string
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
		path, _, _ := strings.Cut(r.webPath, "?")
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

func (s *workspaceShell) chatActions(cx *core.Scope, botID string, compact bool) []core.Node {
	if botID == "" {
		return nil
	}
	sessions := ui.Button{TestID: "open-sessions", Label: locales.Sessions(cx), Icon: lucide.MessagesSquare, Variant: ui.ButtonGhost,
		OnPress: func() { s.open(nativeRoute{kind: routeSessions, botID: botID}) }}
	if !compact {
		sessions.TextFunc = func() string { return cmp.Or(s.chatSessionName.Get(), locales.Sessions(cx)) }
		sessions.TextStyle = core.Style{MaxWidth: core.Pt(180), NumberOfLines: 1, TextOverflow: core.EllipsizeTail}
	}
	return []core.Node{sessions,
		ui.Button{Label: locales.Artifacts(cx), Icon: lucide.FolderOpen, Variant: ui.ButtonGhost, OnPress: func() { s.artifactsBot.Set(botID) }},
		s.botMenu(cx, botID),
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

func (s *workspaceShell) page(cx *core.Scope, route nativeRoute) core.Node {
	switch route.kind {
	case routeBots:
		return s.bots()
	case routeChat:
		return s.chat(cx, route)
	case routeSessions:
		return s.sessions(cx, route.botID)
	case routeBoard:
		return s.board(cx, route.botID)
	case routeTask:
		return s.taskDetail(cx, route.taskKey)
	case routeSettingsIndex:
		return s.settings(cx)
	case routeWeb:
		return nil
	}
	return nil
}

func (s *workspaceShell) selectWeb(route nativeRoute) {
	if route.isWeb() {
		s.webSelection.Update(func(revision uint64) uint64 { return revision + 1 })
	}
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
	if bot == "" && active.isWeb() {
		if rest, ok := strings.CutPrefix(active.webPath, "/b/"); ok {
			bot, _, _ = strings.Cut(rest, "/")
		}
	}
	if !notificationSegment(bot) {
		bot = s.defaultBot()
	}
	if bot == "" {
		return
	}
	next := nativeRoute{kind: routeChat, botID: bot}
	s.shareBot = bot
	if active != next {
		s.open(next)
	}
	s.sharedTick.Update(func(i int) int { return i + 1 })
}

func routeForQuestion(session api.BoardAttentionSession) nativeRoute {
	r := nativeRoute{kind: routeChat, botID: session.BotId}
	if !session.Main {
		r.sessionID = session.Id
	}
	return r
}

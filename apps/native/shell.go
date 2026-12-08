package main

import (
	"cmp"
	"net/url"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

type workspaceShell struct {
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
	if route.kind == routeSettingsIndex {
		return s.settings(cx)
	}
	testID := map[routeKind]string{routeBots: "bots-view", routeChat: "chat-view", routeSessions: "sessions-view", routeBoard: "board-view", routeTask: "task-view"}[route.kind]
	return core.Scroll{TestID: testID, Style: ui.FillRest, Children: []core.Node{core.View{
		Style: core.Style{Padding: core.All(20), Gap: 12}, Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			action := func(title string, next nativeRoute) core.Node {
				return ui.FormRow{Title: title, OnPress: func() { s.open(next) }}
			}
			var rows []core.Node
			switch route.kind {
			case routeBots:
				for _, b := range s.store.bots.Get() {
					rows = append(rows, action(cmp.Or(b.Name, b.ID), nativeRoute{kind: routeChat, botID: b.ID}))
				}
			case routeBoard:
				if attention := s.store.attention.Get(); attention != nil {
					for _, session := range attention.Sessions {
						if session.Question != nil && (route.botID == "" || route.botID == session.BotId) {
							rows = append(rows, action(session.Question.Text, routeForQuestion(session)))
						}
					}
					for _, review := range attention.TaskReviews {
						if route.botID == "" || route.botID == review.AssigneeBotId {
							rows = append(rows, action(review.Title, nativeRoute{kind: routeTask, taskKey: review.Key}))
						}
					}
				}
			case routeChat:
				if route.sessionID > 0 {
					rows = append(rows, core.Text{Content: locales.SessionNumber(cx, strconv.FormatInt(route.sessionID, 10)), Style: ui.TypeBody})
				}
				if route.botID != "" {
					rows = append(rows, action(locales.Sessions(cx), nativeRoute{kind: routeSessions, botID: route.botID}), action(locales.BotSettings(cx), workspaceWebRoute("/b/"+route.botID+"/bot")))
				}
			case routeSessions:
				rows = append(rows, action(locales.MainChat(cx), nativeRoute{kind: routeChat, botID: route.botID}))
			case routeTask, routeSettingsIndex, routeWeb:
			}
			if len(rows) == 0 {
				return core.Text{Content: locales.NoItems(cx), Style: ui.TypeBody, StyleFunc: ui.Colored(ui.ColorsOf(cx).Muted)}
			}
			return ui.FormSection{Children: rows}
		})},
	}}}
}

func routeForQuestion(session api.BoardAttentionSession) nativeRoute {
	r := nativeRoute{kind: routeChat, botID: session.BotId}
	if !session.Main {
		r.sessionID = session.Id
	}
	return r
}

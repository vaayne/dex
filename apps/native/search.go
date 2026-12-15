package main

import (
	"cmp"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/updater"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

func (s *workspaceShell) commandItems(cx *core.Scope) []base.CommandItem {
	var out []base.CommandItem
	add := func(group, label, id string) { out = append(out, base.CommandItem{ID: id, Group: group, Label: label}) }
	bots := s.store.bots.Get()
	botNames := make(map[string]string, len(bots))
	for _, b := range bots {
		name := cmp.Or(b.Name, b.ID)
		botNames[b.ID] = name
		if notificationSegment(b.ID) {
			add(locales.TabBots(cx), name, "/b/"+b.ID)
		}
	}
	a := s.store.attention.Get()
	if a != nil {
		for _, ses := range a.Sessions {
			switch {
			case ses.Question != nil:
				add(locales.NeedsAttention(cx), ses.Question.Text, routeForQuestion(ses).path())
			case ses.State == api.BoardAttentionSessionStateAttention:
				title := strings.TrimSpace(ses.Title)
				if title == "" {
					if ses.Main {
						title = locales.MainChat(cx)
					} else {
						title = "Session #" + strconv.FormatInt(ses.Id, 10)
					}
				}
				add(locales.NeedsAttention(cx), title, routeForQuestion(ses).path())
			}
		}
		for _, review := range a.TaskReviews {
			add(locales.NeedsAttention(cx), cmp.Or(review.Title, review.Key), nativeRoute{kind: routeTask, taskKey: review.Key}.path())
		}
		if a.TaskAttention != nil {
			for _, item := range *a.TaskAttention {
				add(locales.NeedsAttention(cx), cmp.Or(item.Title, item.Key), nativeRoute{kind: routeTask, taskKey: item.Key}.path())
			}
		}
	}
	seenSessions := make(map[sessionKey]bool)
	sessionsGroup := locales.Sessions(cx)
	addSession := func(key sessionKey, rawTitle string) {
		if key.BotID == "" || key.ID <= 0 || !notificationSegment(key.BotID) || seenSessions[key] {
			return
		}
		seenSessions[key] = true
		title := cmp.Or(strings.TrimSpace(rawTitle), "Session #"+strconv.FormatInt(key.ID, 10))
		botName := cmp.Or(botNames[key.BotID], key.BotID)
		add(sessionsGroup, title+" · "+botName, key.route().path())
	}
	if a != nil {
		for _, ses := range a.Sessions {
			if !ses.Main {
				addSession(sessionKey{BotID: ses.BotId, ID: ses.Id}, ses.Title)
			}
		}
		for _, rec := range a.Recent {
			addSession(sessionKey{BotID: rec.BotId, ID: rec.Id}, rec.Title)
		}
	}
	if s.recents.rows != nil {
		for _, visit := range s.recents.rows.Get() {
			addSession(visit.sessionKey, visit.Title)
		}
	}
	navigation := locales.Navigation(cx)
	add(navigation, locales.TabBoard(cx), "/board")
	add(navigation, locales.Automations(cx), automationsPath)
	add(navigation, locales.Artifacts(cx), artifactsPath)
	add(navigation, locales.TabIntegrations(cx), "/integrations")
	add(navigation, locales.Plugins(cx), "/integrations?section=plugins")
	add(navigation, locales.AllSessions(cx), "/sessions")
	add(navigation, locales.TabSettings(cx), "/settings")
	for _, item := range configurationPages {
		add(navigation, item.label(cx), item.route.path())
	}
	add(navigation, locales.SwitchWorkspace(cx), "switch")
	if s.quickAsk != nil {
		add(locales.Actions(cx), locales.QuickAskTitle(cx), "ask")
	}
	if canCheckAppUpdates(cx) {
		add(locales.Actions(cx), locales.CheckAppUpdates(cx), "checkAppUpdates")
	}
	// A Bot can appear both in the Bot group and with a pending question.
	for i := range out {
		out[i].ID = strconv.Itoa(i) + ":" + out[i].ID
	}
	return out
}

func (s *workspaceShell) commandDialog(cx *core.Scope) core.Node {
	items := func() []base.CommandItem { return s.commandItems(cx) }
	cmd := ui.Command{
		TestID: "command-search", Items: items, AutoFocus: true, Placeholder: locales.SearchPlaceholder(cx),
		OnSelect: func(id string) {
			_, id, _ = strings.Cut(id, ":")
			s.search.Set(false)
			switch id {
			case "switch":
				s.switchWorkspace()
			case "ask":
				if s.quickAsk != nil {
					s.quickAsk()
				}
			case "checkAppUpdates":
				updater.Check(cx)
			default:
				if route, ok := parseNativeRoute(id); ok {
					s.open(route)
				}
			}
		},
	}
	onOpenChange := func(v bool, _ base.Reason) { s.search.Set(v) }
	if !ui.Touch(cx) {
		return ui.CommandDialog{Open: s.search.Get, OnOpenChange: onOpenChange, Command: cmd}
	}
	// On touch screens, ui.Dialog mounts a bottom sheet inside core.Overlay above the keyboard-padded root view;
	// reserve KeyboardHeight inside the sheet so the search results stay visible above the software keyboard.
	cmd.Style = core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}
	cmd.OnCancel = func() { s.search.Set(false) }
	return ui.Dialog{
		Open:         s.search.Get,
		OnOpenChange: onOpenChange,
		Bare:         true,
		Label:        locales.Search(cx),
		TestID:       "command-search-dialog",
		StyleFunc: func() core.Style {
			env := cx.Env()
			kb := env.KeyboardHeight()
			safe := env.SafeArea()
			avail := max(core.Points(220), env.Window().Height-safe.Top-12)
			bottom := kb
			if bottom == 0 {
				bottom = safe.Bottom
			}
			return core.Style{
				Height:    core.Pt(min(avail, bottom+440)),
				MaxHeight: core.Pt(avail),
				Padding:   core.Edges{Bottom: bottom},
			}
		},
		Children: []core.Node{cmd},
	}
}

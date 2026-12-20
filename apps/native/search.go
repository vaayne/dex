package main

import (
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/updater"
	"github.com/recally-io/dex/apps/native/locales"
)

func (s *workspaceShell) commandItems(cx *core.Scope) []base.CommandItem {
	var out []base.CommandItem
	add := func(group, label, id string) { out = append(out, base.CommandItem{ID: id, Group: group, Label: label}) }
	m := s.store.model()
	for _, bot := range m.Bots {
		add(locales.TabBots(cx), bot.Name, nativeAction{Action: "openSession", BotID: bot.ID}.key())
	}
	for _, group := range m.SessionGroups {
		for _, row := range group.Sessions {
			if row.Kind == "Main" {
				continue
			}
			add(group.Label, row.Title+" · "+s.botName(cx, row.BotID), row.action().key())
		}
	}
	navigation := locales.Navigation(cx)
	for _, item := range m.Items {
		add(navigation, rootLabel(cx, item.ID), item.ID)
	}
	add(navigation, locales.Automations(cx), nativeAction{Action: "openAutomations", BotID: m.CurrentBotID}.key())
	add(navigation, locales.Artifacts(cx), nativeAction{Action: "openArtifacts", BotID: m.CurrentBotID}.key())
	add(navigation, locales.SwitchWorkspace(cx), "switch")
	if s.quickAsk != nil {
		add(locales.Actions(cx), locales.QuickAskTitle(cx), "ask")
	}
	if canCheckAppUpdates(cx) {
		add(locales.Actions(cx), locales.CheckAppUpdates(cx), "checkAppUpdates")
	}
	return out
}

func (s *workspaceShell) commandDialog(cx *core.Scope) core.Node {
	items := func() []base.CommandItem { return s.commandItems(cx) }
	cmd := ui.Command{
		TestID: "command-search", Items: items, AutoFocus: true, Placeholder: locales.SearchPlaceholder(cx),
		OnSelect: func(id string) {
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
				s.selectAction(id)
			}
		},
	}
	onOpenChange := func(v bool, _ base.Reason) { s.search.Set(v) }
	if !ui.Touch(cx) {
		return ui.CommandDialog{Open: s.search.Get, OnOpenChange: onOpenChange, Command: cmd}
	}
	// NSGo lifts the sheet above the keyboard. Pad only the exposed safe area.
	cmd.Style = core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}
	cmd.OnCancel = func() { s.search.Set(false) }
	return nativeDialog{
		Open:         s.search.Get,
		OnOpenChange: onOpenChange,
		Bare:         true,
		Label:        locales.Search(cx),
		TestID:       "command-search-dialog",
		StyleFunc: func() core.Style {
			env := cx.Env()
			bottom := max(0, env.SafeArea().Bottom-env.KeyboardHeight())
			return core.Style{
				Height:  core.Pt(440 + bottom),
				Padding: core.Edges{Bottom: bottom},
			}
		},
		Children: []core.Node{cmd},
	}
}

func rootLabel(cx *core.Scope, id string) string {
	return map[string]string{"bots": locales.TabBots(cx), "board": locales.TabBoard(cx), "integrations": locales.TabIntegrations(cx), "settings": locales.TabSettings(cx), "sessions": locales.AllSessions(cx)}[id]
}

func (s *workspaceShell) selectAction(key string) {
	key = strings.TrimPrefix(key, "unread:")
	action, rest, _ := strings.Cut(key, ":")
	bot, id, _ := strings.Cut(rest, ":")
	session, _ := strconv.ParseInt(id, 10, 64)
	s.action(nativeAction{Action: action, BotID: bot, SessionID: session})
}

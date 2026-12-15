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
)

func (s *workspaceShell) commandDialog(cx *core.Scope) core.Node {
	items := func() []base.CommandItem {
		var out []base.CommandItem
		add := func(group, label, id string) { out = append(out, base.CommandItem{ID: id, Group: group, Label: label}) }
		for _, b := range s.store.bots.Get() {
			if notificationSegment(b.ID) {
				add(locales.TabBots(cx), cmp.Or(b.Name, b.ID), "/b/"+b.ID)
			}
		}
		if a := s.store.attention.Get(); a != nil {
			for _, ses := range a.Sessions {
				if ses.Question != nil {
					add(locales.NeedsAttention(cx), ses.Question.Text, routeForQuestion(ses).path())
				}
			}
			for _, review := range a.TaskReviews {
				add(locales.NeedsAttention(cx), cmp.Or(review.Title, review.Key), nativeRoute{kind: routeTask, taskKey: review.Key}.path())
			}
		}
		navigation := locales.Navigation(cx)
		add(navigation, locales.TabBoard(cx), "/board")
		add(navigation, locales.Artifacts(cx), artifactsPath)
		add(navigation, locales.TabIntegrations(cx), "/integrations")
		add(navigation, locales.Plugins(cx), "/integrations?section=plugins")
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

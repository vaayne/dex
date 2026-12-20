package main

import (
	"cmp"
	"context"
	"net/http"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

func (s *workspaceShell) bots(cx *core.Scope) core.Node {
	sizes := shellSizes(cx)
	colors := ui.ColorsOf(cx)
	separator := func() core.Color { return colors.Text().Faded(sizes.SeparatorAlpha) }
	rows := core.Each(func() []navigationBot { return s.store.model().Bots }, func(b navigationBot) string { return b.ID }, func(row *core.Scope, bot func() navigationBot, index func() int) core.Node {
		name := func() string { b := bot(); return cmp.Or(b.Name, b.ID) }
		id := bot().ID

		menuOpen := core.NewSignal(row, false)
		trigger := base.Button{
			TestID: "bot-" + id, LabelFunc: name,
			OnPress: func(core.PressEvent) {
				if !menuOpen.GetUntracked() {
					s.action(nativeAction{Action: "openSession", BotID: id})
				}
			},
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12, Padding: core.Symmetric(12, 16), MinHeight: core.Pt(sizes.RowMin)},
			StyleFunc: func() core.Style {
				st := core.Style{Pressed: &core.Style{Background: cx.Palette().SurfacePressed}}
				if index() > 0 {
					st.Borders = core.Edges{Top: 1}
					st.BorderColor = separator()
				}
				return st
			},
			Children: []core.Node{
				core.View{Style: core.Style{Width: core.Pt(sizes.Avatar), Height: core.Pt(sizes.Avatar), CornerRadius: sizes.RadiusRow, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, FlexShrink: core.NoShrink}, StyleFunc: func() core.Style { return core.Style{Background: colors.Accent().Faded(0.12)} }, Children: []core.Node{s.botAvatarNode(id, sizes.Avatar-8)}},
				core.Dynamic(func(*core.Scope) core.Node {
					unread := bot().Unread
					preview := locales.MainChat(row)
					if unread > 0 {
						preview = locales.NeedsAttention(row)
					}
					line := core.Style{FontSize: sizes.Detail, TextOverflow: core.EllipsizeTail}
					nodes := core.Group{core.View{Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(0), Gap: 2}), Children: []core.Node{
						core.Text{ContentFunc: name, MaxLines: 1, Style: core.Style{FontSize: sizes.Body, FontWeight: sizes.WeightName, TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(colors.Text)},
						core.Text{Content: cmp.Or(preview, locales.MainChat(row)), MaxLines: 1, Style: line, StyleFunc: ui.Colored(colors.Muted)},
					}}}
					if unread > 0 {
						nodes = append(nodes, ui.Badge{Text: attentionBadge(unread), Variant: ui.BadgeAccent})
					}
					if iphoneNav(row) {
						chevron := lucide.ChevronRight
						if row.Env().RTL() {
							chevron = lucide.ChevronLeft
						}
						nodes = append(nodes, ui.Icon(chevron, sizes.Detail, colors.Muted))
					}
					return nodes
				}),
			},
		}
		items := s.botMenu(row, id, false)
		// A long press also releases the row button. Keep the menu open on release.
		return ui.ContextMenu{Open: menuOpen.Get, OnOpenChange: func(open bool, _ base.Reason) { menuOpen.Set(open) }, Trigger: trigger, Children: items}
	})
	search := base.Button{TestID: "mobile-search", Label: locales.Search(cx), OnPress: func(core.PressEvent) { s.search.Set(true) }, Style: core.Style{MinHeight: core.Pt(sizes.Target), JustifyContent: core.JustifyCenter}, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Symmetric(0, 12), Height: core.Pt(sizes.FieldHeight), CornerRadius: sizes.RadiusField}, StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().SurfaceHover} }, Children: []core.Node{
			ui.Icon(lucide.Search, sizes.HeaderIcon, colors.Muted), core.Text{Content: locales.Search(cx), Style: core.Style{FontSize: sizes.Body}, StyleFunc: ui.Colored(colors.Text)},
		}},
	}}
	list := viewScroll("bots-view", search, core.View{Style: core.Style{CornerRadius: sizes.RadiusGroup, Overflow: core.Hidden}, StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Surface} }, Children: []core.Node{rows}})
	list.Ref = &s.botsScroll
	list.OnRefresh = s.refreshNavigation
	return list
}

func (s *workspaceShell) createBotDialog(cx *core.Scope) core.Node {
	name, instructions := core.NewSignal(cx, ""), core.NewSignal(cx, "")
	action := newViewAction(cx, s)
	create := func() {
		title, prompt := strings.TrimSpace(name.Get()), strings.TrimSpace(instructions.Get())
		if title == "" {
			return
		}
		input := api.CreateBotInput{Name: title}
		if prompt != "" {
			input.Instructions = &prompt
		}
		var bot api.Bot
		action.run(func(ctx context.Context) error {
			return s.client.doJSON(ctx, http.MethodPost, "/api/bots", input, &bot)
		}, func(err error) {
			if err == nil {
				s.createBot.Set(false)
				name.Set("")
				instructions.Set("")
				s.action(nativeAction{Action: "openSession", BotID: bot.ID})
			}
		})
	}
	return viewDialog(cx, locales.CreateBot(cx), s.createBot, action.busy.Get, []core.Node{
		ui.Input{Label: locales.BotName(cx), Placeholder: locales.BotName(cx), TestID: "bot-name", Value: name.Get, OnChange: name.Set, AutoFocus: true},
		ui.Input{Label: locales.Instructions(cx), Placeholder: locales.Instructions(cx), TestID: "bot-instructions", Value: instructions.Get, OnChange: instructions.Set, Multiline: true, Style: core.Style{MinHeight: core.Pt(92)}},
		action.feedback(),
	}, []core.Node{ui.Button{Text: locales.CreateBot(cx), TestID: "submit-bot", OnPress: create, Disabled: func() bool { return action.busy.Get() || strings.TrimSpace(name.Get()) == "" }}})
}

func actionLabels(cx *core.Scope) map[string]struct{ label, id string } {
	return map[string]struct{ label, id string }{
		"openSession":     {locales.MainChat(cx), "main-chat"},
		"openAllSessions": {locales.AllSessions(cx), "all-sessions"},
		"newSession":      {locales.NewIsolatedSession(cx), "new-session"},
		"openArtifacts":   {locales.Artifacts(cx), "artifacts"},
		"openRunner":      {locales.Runners(cx), "runner"},
		"openBotSettings": {locales.BotSettings(cx), "settings"},
		"openAutomations": {locales.Automations(cx), "automations"},
	}
}

func (s *workspaceShell) botMenu(cx *core.Scope, id string, onMain bool) []core.Node {
	labels := actionLabels(cx)
	actions := func() []string {
		for _, bot := range s.store.model().Bots {
			if bot.ID == id {
				return bot.Actions
			}
		}
		return nil
	}
	// Keep the pressed row mounted when a new model arrives before touch-up.
	return []core.Node{core.Each(actions, func(id string) string { return id }, func(cx *core.Scope, value func() string, _ func() int) core.Node {
		action := value()
		label, ok := labels[action]
		if !ok {
			return nil
		}
		item := ui.MenuItem{Text: label.label, TestID: "bot-menu-" + label.id, OnSelect: func() { s.action(nativeAction{Action: action, BotID: id}) }}
		if action == "openSession" && onMain {
			item.Trailing = ui.Icon(lucide.Check, 14, ui.ColorsOf(cx).Text)
		}
		return item
	})}
}

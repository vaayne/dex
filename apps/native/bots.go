package main

import (
	"cmp"
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

func botsLoadingSkeleton(cx *core.Scope) core.Node {
	sizes := shellSizes(cx)
	colors := ui.ColorsOf(cx)
	fill := func() core.Style {
		return core.Style{Background: ui.Alpha(colors.Text(), 0.08)}
	}
	bar := func(width, height, radius core.Points) core.Node {
		return core.View{Style: core.Style{Width: core.Pt(width), Height: core.Pt(height), CornerRadius: radius}, StyleFunc: fill}
	}
	nameWidths := []core.Points{96, 128, 112, 80}
	detailWidths := []core.Points{192, 160, 176, 144}
	var rows []core.Node
	for i := range nameWidths {
		rows = append(rows, core.View{
			TestID: "bots-skeleton-row",
			Style:  core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12, Padding: core.Symmetric(12, 16), MinHeight: core.Pt(sizes.RowMin)},
			Children: []core.Node{
				core.View{Style: core.Style{Width: core.Pt(sizes.Avatar), Height: core.Pt(sizes.Avatar), CornerRadius: sizes.RadiusField, FlexShrink: core.NoShrink}, StyleFunc: fill},
				core.View{Style: core.Style{Direction: core.Column, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 8}, Children: []core.Node{
					bar(nameWidths[i], 12, sizes.RadiusPill),
					bar(detailWidths[i], 8, sizes.RadiusPill),
				}},
				core.View{Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4, FlexShrink: core.NoShrink}, StyleFunc: fill},
			},
		})
	}
	return core.View{
		TestID: "navigation-loading",
		Label:  locales.Loading(cx),
		Style:  core.Style{FlexGrow: 1, Padding: core.All(16), Gap: 16},
		Children: []core.Node{
			core.View{TestID: "bots-skeleton-search", Style: core.Style{Height: core.Pt(sizes.FieldHeight), CornerRadius: sizes.RadiusField}, StyleFunc: fill},
			core.View{
				TestID: "bots-skeleton",
				Style:  core.Style{CornerRadius: sizes.RadiusGroup, BorderWidth: 1, Overflow: core.Hidden},
				StyleFunc: func() core.Style {
					return core.Style{Background: colors.Surface(), BorderColor: cx.Palette().Border}
				},
				Children: rows,
			},
		},
	}
}

func (s *workspaceShell) bots(cx *core.Scope) core.Node {
	sizes := shellSizes(cx)
	colors := ui.ColorsOf(cx)
	separator := func() core.Color { return colors.Text().Faded(sizes.SeparatorAlpha) }
	rows := core.Each(func() []navigationBot { return s.model().Bots }, func(b navigationBot) string { return b.ID }, func(row *core.Scope, bot func() navigationBot, index func() int) core.Node {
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
					state := bot()
					preview := locales.MainChat(row)
					switch {
					case state.Status == "needs":
						preview = "Needs attention"
					case state.Status == "working":
						preview = "Working"
					case state.Unread > 0:
						preview = locales.MainChat(row) + " · " + strconv.Itoa(state.Unread) + " unread"
					}
					line := core.Style{FontSize: sizes.Detail, TextOverflow: core.EllipsizeTail}
					nodes := core.Group{core.View{Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(0), Gap: 2}), Children: []core.Node{
						core.Text{ContentFunc: name, MaxLines: 1, Style: core.Style{FontSize: sizes.Body, FontWeight: sizes.WeightName, TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(colors.Text)},
						core.Text{Content: cmp.Or(preview, locales.MainChat(row)), MaxLines: 1, Style: line, StyleFunc: ui.Colored(colors.Muted)},
					}}}
					dotColor := ""
					switch {
					case state.Status == "needs":
						dotColor = "warningSolid"
					case state.Status == "working":
						dotColor = "successSolid"
					case state.Unread > 0:
						dotColor = "blueSolid"
					}
					if dotColor != "" {
						nodes = append(nodes, core.View{
							Style:     core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4, FlexShrink: core.NoShrink},
							StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Colors[dotColor]} },
						})
					}
					nodes = append(nodes, ui.Icon(lucide.ChevronRight, 16, colors.Muted))
					return nodes
				}),
			},
		}
		items := s.botMenu(row, id, false)
		// A long press also releases the row button. Keep the menu open on release.
		return ui.ContextMenu{Open: menuOpen.Get, OnOpenChange: func(open bool, _ base.Reason) { menuOpen.Set(open) }, Trigger: trigger, Children: items}
	})
	search := base.Button{TestID: "mobile-search", Label: locales.Search(cx), OnPress: func(core.PressEvent) { s.search.Set(true) }, Style: core.Style{MinHeight: core.Pt(sizes.Target), JustifyContent: core.JustifyCenter}, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Symmetric(0, 12), Height: core.Pt(sizes.FieldHeight), CornerRadius: sizes.RadiusField}, StyleFunc: func() core.Style { return core.Style{Background: ui.Alpha(colors.Text(), 0.05)} }, Children: []core.Node{
			ui.Icon(lucide.Search, sizes.HeaderIcon, colors.Muted), core.Text{Content: "Search bots", Style: core.Style{FontSize: sizes.Body}, StyleFunc: ui.Colored(colors.Muted)},
		}},
	}}
	sectionHeader := core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Padding: core.Edges{Left: 4, Right: 4, Bottom: 4}},
		Children: []core.Node{
			core.Text{Content: "BOTS", Style: core.Style{FontSize: sizes.Section, FontWeight: sizes.WeightName}, StyleFunc: ui.Colored(colors.Muted)},
			core.Text{ContentFunc: func() string { return strconv.Itoa(len(s.model().Bots)) }, Style: core.Style{FontSize: sizes.Section, FontWeight: sizes.WeightName}, StyleFunc: ui.Colored(colors.Muted)},
		},
	}
	group := core.View{
		Style: core.Style{Gap: 6},
		Children: []core.Node{sectionHeader, core.View{Style: core.Style{CornerRadius: sizes.RadiusGroup, BorderWidth: 1, Overflow: core.Hidden}, StyleFunc: func() core.Style {
			return core.Style{Background: cx.Palette().Surface, BorderColor: cx.Palette().Border}
		}, Children: []core.Node{rows}}},
	}
	list := viewScroll("bots-view", search, group)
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
	var menu []core.Node
	labels := actionLabels(cx)
	for _, bot := range s.model().Bots {
		if bot.ID != id {
			continue
		}
		for _, action := range bot.Actions {
			label, ok := labels[action]
			if !ok {
				continue
			}
			item := ui.MenuItem{Text: label.label, TestID: "bot-menu-" + label.id, OnSelect: func() { s.action(nativeAction{Action: action, BotID: id}) }}
			if action == "openSession" && onMain {
				item.Trailing = ui.Icon(lucide.Check, 14, ui.ColorsOf(cx).Text)
			}
			menu = append(menu, item)
		}
	}
	return menu
}

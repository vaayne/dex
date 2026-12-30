package main

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/vaayne/dex/apps/native/locales"
	"github.com/vaayne/dex/internal/api"
)

// Keep the scroll container and search field mounted while Web owns a detail or dialog.
func (s *workspaceShell) chatsHome(cx *core.Scope) core.Node {
	s.store.setMainPreviews(true)
	cx.Cleanup(func() { s.store.setMainPreviews(false) })
	query := core.NewSignal(cx, "")
	sizes := shellSizes(cx)
	colors := ui.ColorsOf(cx)
	action := func(label string, icon func() *core.SVG, run func()) core.Node {
		return ui.Button{Icon: icon, Label: label, Variant: ui.ButtonGhost, Side: sizes.Target, OnPress: func() { cx.DismissKeyboard(); run() }}
	}
	return core.View{TestID: "native-chats", Style: core.Style{Position: core.Absolute, Left: core.Pt(0), Right: core.Pt(0), Top: core.Pt(0), Bottom: core.Pt(0), Gap: 8},
		StyleFunc: func() core.Style {
			if strings.TrimRight(s.activePath(), "/") != "/bots" || s.webOverlays.Get() > 0 {
				return core.Style{Visibility: core.VisibilityHidden}
			}
			var bottom core.Points // mobileWorkspaceContent already insets the keyboard.
			if !androidPlatform(cx) && cx.Env().KeyboardHeight() == 0 {
				bottom = max(s.currentTabBarHeightTracked(), cx.Env().SafeArea().Bottom+defaultIOSTabBarHeight)
			}
			return core.Style{Background: colors.Background(), Padding: core.Edges{Top: cx.Env().SafeArea().Top, Left: 12, Right: 12, Bottom: bottom}}
		},
		Children: []core.Node{
			core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter}, Children: []core.Node{
				action(locales.SwitchWorkspace(cx), lucide.RefreshCw, s.switchWorkspace),
				core.Text{Content: "Chats", Role: core.RoleHeader, Style: core.Style{FlexGrow: 1, FontSize: sizes.Title, FontWeight: ui.Semibold}, StyleFunc: colorStyle(colors.Text)},
				action(locales.NavSearch(cx), lucide.Search, func() { s.sendCommand("search") }),
				action(locales.NavNewBot(cx), lucide.Plus, func() { s.sendCommand("new-bot") }),
			}},
			ui.Input{TestID: "chats-search", Placeholder: "Search chats", Label: "Search chats", Value: query.Get, OnChange: query.Set, Style: core.Style{Height: core.Pt(sizes.Target), FontSize: sizes.Body}},
			core.View{Style: core.Style{Direction: core.Row, JustifyContent: core.JustifySpaceEvenly}, Children: []core.Node{
				ui.Button{Text: locales.NavIntegrations(cx), Variant: ui.ButtonGhost, OnPress: func() { cx.DismissKeyboard(); s.navigate("/integrations") }},
				ui.Button{Text: "Automations", Variant: ui.ButtonGhost, OnPress: func() { cx.DismissKeyboard(); s.navigate("/automations") }},
			}},
			core.Scroll{TestID: "chats-list", Style: ui.FillRest, Children: []core.Node{
				core.Dynamic(func(cx *core.Scope) core.Node {
					bots := slices.Clone(s.botList())
					board := s.store.attention.Get()
					previews := map[string]api.MainPreview{}
					status := map[string]string{}
					if board != nil {
						if board.MainPreviews != nil {
							for _, p := range *board.MainPreviews {
								previews[p.BotId] = p
							}
						}
						for _, a := range board.Sessions {
							if !a.Main {
								continue
							}
							switch a.State {
							case api.BoardAttentionSessionStateDone, api.BoardAttentionSessionStateFailed:
								status[a.BotId] = "● Unread"
							case api.BoardAttentionSessionStateRunning:
								status[a.BotId] = "Running"
							case api.BoardAttentionSessionStateQueued:
								status[a.BotId] = "Queued"
							case api.BoardAttentionSessionStateOffline:
								status[a.BotId] = "Offline"
							case api.BoardAttentionSessionStateAttention:
								status[a.BotId] = locales.NavNeedsYou(cx)
							}
						}
					}
					slices.SortStableFunc(bots, func(a, b api.Bot) int { return cmp.Compare(previews[b.ID].At, previews[a.ID].At) })
					term := strings.ToLower(strings.TrimSpace(query.Get()))
					var rows []core.Node
					for _, b := range bots {
						p := previews[b.ID]
						if !strings.Contains(strings.ToLower(b.Name+" "+b.ID+" "+p.Text), term) {
							continue
						}
						stamp := ""
						if p.At > 0 {
							t := time.UnixMilli(p.At)
							stamp = t.Format("Jan 2")
							if t.YearDay() == time.Now().YearDay() && t.Year() == time.Now().Year() {
								stamp = t.Format("15:04")
							}
						}
						text := strings.Join(strings.Fields(p.Text), " ")
						rows = append(rows, core.View{TestID: "chat-" + b.ID, Role: core.RoleButton, Label: strings.Join([]string{b.Name, status[b.ID], text, stamp}, " "), Style: core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignCenter, MinHeight: core.Pt(64)}, OnPress: func(core.PressEvent) { cx.DismissKeyboard(); s.navigate("/b/" + b.ID) }, Children: []core.Node{
							navBotAvatar(s.ctx, cx, s.target, s.client, b, 40, s.avatarTick),
							core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 4}, Children: []core.Node{
								core.Text{Content: b.Name, MaxLines: 1, Style: core.Style{FontSize: sizes.Body, FontWeight: ui.Semibold}, StyleFunc: colorStyle(colors.Text)},
								core.Text{Content: text, MaxLines: 1, Style: core.Style{FontSize: sizes.Detail}, StyleFunc: colorStyle(colors.Muted)},
							}},
							core.View{Style: core.Style{AlignItems: core.AlignEnd, Gap: 4}, Children: []core.Node{
								core.Text{Content: stamp, Style: core.Style{FontSize: sizes.Caption}, StyleFunc: colorStyle(colors.Muted)},
								core.Text{Content: status[b.ID], Style: core.Style{FontSize: sizes.Caption, FontWeight: ui.Semibold}, StyleFunc: colorStyle(colors.Text)},
							}},
						}})
					}
					if len(rows) == 0 {
						message := "No chats"
						if term != "" {
							message = "No matching chats"
						}
						if bots == nil {
							message = "Loading chats…"
						}
						rows = append(rows, core.Text{Content: message, StyleFunc: colorStyle(colors.Muted)})
					}
					if !s.store.connected.Get() || s.store.feedFailed.Get() {
						rows = append(rows, ui.Button{Text: "Reconnecting · Retry", OnPress: s.store.retry})
					}
					return core.View{Children: rows}
				}),
			}},
		}}
}

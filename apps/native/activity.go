package main

import (
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

func (s *workspaceShell) reloadPane() {
	s.store.navigation.Set(nil)
	s.reload.Set(s.reload.GetUntracked() + 1)
}

func (s *workspaceShell) action(a nativeAction) {
	if s.host.ready && s.host.send != nil {
		s.sessionsOpen.Set(false)
		s.awaitingWeb = !s.activeRoute().isWeb() && a.Action != "openSession" && a.Action != "newSession"
		s.host.send("dex-native-action", a)
	}
}

func (m navigationModel) badge(id string) int {
	for _, item := range m.Items {
		if item.ID == id {
			return item.Badge
		}
	}
	return 0
}

func (a nativeAction) key() string {
	if a.BotID == "" {
		return a.Action
	}
	return a.Action + ":" + a.BotID + ":" + strconv.FormatInt(a.SessionID, 10)
}

func (row navigationSession) action() nativeAction {
	return nativeAction{Action: "openSession", BotID: row.BotID, SessionID: row.ID}
}

func (row navigationSession) glyph(cx *core.Scope) core.Node {
	size := shellSizes(cx).Avatar
	switch row.State {
	case "attention":
		return sessionStatusGlyph(cx, size, "needs", "", false)
	case "failed":
		return sessionStatusGlyph(cx, size, "needs", "failed", false)
	case "running":
		return sessionStatusGlyph(cx, size, "running", "", false)
	case "idle":
		return sessionStatusGlyph(cx, size, "", "", true)
	}
	if row.Unread {
		return sessionStatusGlyph(cx, size, "", "unread", false)
	}
	return sessionStatusIcon(cx, api.SessionActivityState(row.State), size)
}

func (s *workspaceShell) sessionRow(cx *core.Scope, row navigationSession) ui.SidebarItem {
	state := api.SessionActivityState(row.State)
	_, _, label := sessionStatus(cx, state)
	if row.Unread {
		label += " · " + locales.SessionUnread(cx)
	}
	// NSGo keeps custom content for a keyed item. Use its live label and subtitle.
	return ui.SidebarItem{
		ID: row.action().key(), TestID: "session-" + row.BotID + "-" + strconv.FormatInt(row.ID, 10),
		Text: row.Title, Subtitle: s.botName(cx, row.BotID) + " · " + label,
		LeadingWidth: shellSizes(cx).Avatar,
		Leading: core.Dynamic(func(cx *core.Scope) core.Node {
			for _, group := range s.store.model().SessionGroups {
				for _, current := range group.Sessions {
					if current.ID == row.ID && current.BotID == row.BotID {
						return current.glyph(cx)
					}
				}
			}
			return nil
		}),
	}
}

func (s *workspaceShell) sessionSections(cx *core.Scope, botID, query string, all bool) []ui.SidebarSection {
	var sections []ui.SidebarSection
	for _, group := range s.store.model().SessionGroups {
		section := ui.SidebarSection{TestID: "sessions-" + group.ID, Title: group.Label, Collapsible: true, DefaultClosed: group.CollapsedByDefault && !all}
		for _, row := range group.Sessions {
			if (botID == "" || row.BotID == botID) && (query == "" || strings.Contains(strings.ToLower(row.Title+" "+s.botName(cx, row.BotID)), query)) {
				section.Items = append(section.Items, s.sessionRow(cx, row))
			}
		}
		if len(section.Items) > 0 {
			sections = append(sections, section)
		}
	}
	return sections
}

func (s *workspaceShell) sessions(cx *core.Scope, active func() nativeRoute) core.Node {
	query := core.NewSignal(cx, "")
	label := func() string {
		if id := active().botID; id != "" {
			return s.botName(cx, id)
		}
		return "All bots"
	}
	filter := ui.Menu{TestID: "sessions-bot-filter", LabelFunc: label, Trigger: ui.Button{TextFunc: label, Icon: lucide.ChevronDown, Variant: ui.ButtonGhost}, Children: []core.Node{
		core.Dynamic(func(*core.Scope) core.Node {
			item := func(id, name string) core.Node {
				return ui.MenuItem{Text: name, Checked: func() bool { return active().botID == id }, OnSelect: func() { s.action(nativeAction{Action: "openAllSessions", BotID: id}) }}
			}
			items := core.Group{item("", "All bots")}
			for _, bot := range s.store.model().Bots {
				items = append(items, item(bot.ID, bot.Name))
			}
			return items
		}),
	}}
	return core.View{TestID: "sessions-view", Style: ui.FillRest, Children: []core.Node{
		ui.Input{TestID: "sessions-search", Label: "Search sessions", Placeholder: "Search title or Bot name", Value: query.Get, OnChange: query.Set},
		filter,
		ui.Sidebar{OnSelect: s.selectAction, SectionsFunc: func() []ui.SidebarSection {
			return s.sessionSections(cx, active().botID, strings.ToLower(strings.TrimSpace(query.Get())), true)
		}},
	}}
}

func (s *workspaceShell) sessionsSheet(cx *core.Scope) core.Node {
	return nativeDialog{TestID: "sessions-sheet", Open: s.sessionsOpen.Get, OnOpenChange: func(open bool, _ base.Reason) { s.sessionsOpen.Set(open) }, Label: locales.Sessions(cx),
		Style: core.Style{Height: core.Pct(80)}, Children: []core.Node{
			ui.Sidebar{TestID: "sheet-sessions", OnSelect: s.selectAction, SectionsFunc: func() []ui.SidebarSection {
				id := s.activeRoute().botID
				sections := s.sessionSections(cx, "", "", true)
				if id != "" {
					sections = append([]ui.SidebarSection{{Title: s.botName(cx, id), Items: []ui.SidebarItem{{ID: nativeAction{Action: "openSession", BotID: id}.key(), Text: locales.MainChat(cx), Menu: s.botMenu(cx, id, false)}}}}, sections...)
				}
				return append(sections, ui.SidebarSection{Items: []ui.SidebarItem{{ID: "sessions", Text: locales.AllSessions(cx)}}})
			}},
		}}
}

const sessionStalledState api.SessionActivityState = "stalled"

// sessionStatus supplies the same icon and label to each native session surface.
func sessionStatus(cx *core.Scope, state api.SessionActivityState) (func() *core.SVG, func() core.Color, string) {
	colors := ui.ColorsOf(cx)
	switch state {
	case api.SessionActivityStateAttention:
		return lucide.MessageCircleQuestionMark, colors.Warn, locales.SessionNeedsYou(cx)
	case sessionStalledState:
		return lucide.TriangleAlert, colors.Warn, locales.Stalled(cx)
	case api.SessionActivityStateRunning:
		return lucide.LoaderCircle, colors.Accent, locales.SessionRunning(cx)
	case api.SessionActivityStateOffline:
		return lucide.Unplug, colors.Muted, locales.SessionOffline(cx)
	case api.SessionActivityStateDone:
		return lucide.CircleCheck, colors.Up, locales.SessionDone(cx)
	case api.SessionActivityStateFailed:
		return lucide.CircleX, colors.Danger, locales.SessionFailed(cx)
	case api.SessionActivityStateQueued:
		return lucide.CircleDashed, colors.Muted, locales.SessionQueued(cx)
	case api.SessionActivityStateIdle:
		return lucide.Circle, colors.Muted, locales.Idle(cx)
	}
	return lucide.Circle, colors.Muted, locales.Idle(cx)
}

// sessionStatusIcon keeps the running indicator in motion unless the Owner reduces motion.
func sessionStatusIcon(cx *core.Scope, state api.SessionActivityState, size core.Points) core.Node {
	if state == "" {
		return ui.Icon(lucide.MessageCircle, size, ui.ColorsOf(cx).Muted)
	}
	icon, tint, _ := sessionStatus(cx, state)
	if state != api.SessionActivityStateRunning {
		return ui.Icon(icon, size, tint)
	}
	return core.Dynamic(func(inner *core.Scope) core.Node {
		style := core.Style{Width: core.Pt(size), Height: core.Pt(size), FlexShrink: core.NoShrink}
		if !ui.ReduceMotion(inner) {
			turn := core.NewAnimatedValue(inner, 0)
			inner.StartAnimation(core.ValueKeyframes(turn, core.KeyframeTiming{
				Duration: time.Second, Iterations: core.Forever, Easing: core.Easing{Bezier: core.Linear},
			}, core.Stops(0, 360)...), nil)
			style.Animated = &core.AnimatedStyle{Rotate: turn}
		}
		return core.View{Style: style, Children: []core.Node{ui.Icon(icon, size, tint)}}
	})
}

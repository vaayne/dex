package main

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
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

type sessionKey struct {
	BotID string `json:"botId"`
	ID    int64  `json:"id"`
}

func (key sessionKey) route() nativeRoute {
	return nativeRoute{kind: routeChat, botID: key.BotID, sessionID: key.ID}
}

type recentVisit struct {
	sessionKey
	Title string `json:"title"`
	At    int64  `json:"at"`
}

type recentVisits struct {
	rows *core.Signal[[]recentVisit]
	save func([]recentVisit)
}

func newRecentVisits(cx *core.Scope, workspace string) recentVisits {
	storage := cx.Storage()
	key := "dex-recent-sessions:" + workspace
	raw := core.Untracked(cx, func() string { value, _ := storage.GetItem(key); return value })
	var rows []recentVisit
	if json.Unmarshal([]byte(raw), &rows) != nil {
		rows = nil
	}
	return recentVisits{rows: core.NewSignalFunc(cx, rows, slices.Equal), save: func(rows []recentVisit) {
		data, _ := json.Marshal(rows)
		_ = storage.SetItem(key, string(data))
	}}
}

func (r recentVisits) put(rows []recentVisit) {
	r.rows.Set(rows)
	r.save(rows)
}

func (r recentVisits) remove(key sessionKey) {
	rows := slices.Clone(r.rows.GetUntracked())
	r.put(slices.DeleteFunc(rows, func(row recentVisit) bool { return row.sessionKey == key }))
}

func (r recentVisits) record(visit recentVisit, refreshTitle bool) {
	rows := slices.Clone(r.rows.GetUntracked())
	if refreshTitle {
		if i := slices.IndexFunc(rows, func(row recentVisit) bool { return row.sessionKey == visit.sessionKey }); i >= 0 && rows[i].Title != visit.Title {
			rows[i].Title = visit.Title
			r.put(rows)
		}
		return
	}
	rows = slices.DeleteFunc(rows, func(row recentVisit) bool { return row.sessionKey == visit.sessionKey })
	rows = slices.Insert(rows, 0, visit)
	r.put(rows[:min(len(rows), 20)])
}

type activityRow struct {
	sessionKey
	title string
	since int64
	state api.SessionActivityState
	text  string
}

type sessionActivityView struct {
	status []activityRow
	recent []recentVisit
	need   int
	dot    api.SessionActivityState
	label  string
}

func sessionActivity(board *api.BoardAttention, now int64, visits []recentVisit, current sessionKey) sessionActivityView {
	view := sessionActivityView{label: "Activity"}
	titles := map[sessionKey]string{}
	occupied := map[sessionKey]bool{}
	counts := map[api.SessionActivityState]int{}
	if board != nil {
		for _, row := range board.Recent {
			titles[sessionKey{row.BotId, row.Id}] = row.Title
		}
		for _, row := range board.Sessions {
			key := sessionKey{row.BotId, row.Id}
			_, eligible := titles[key]
			titles[key] = cmp.Or(strings.TrimSpace(row.Title), titles[key])
			if row.State != api.BoardAttentionSessionStateAttention && (row.Main || !eligible) {
				continue
			}
			state := boardSessionState(row, now)
			title := cmp.Or(strings.TrimSpace(row.Title), "Session #"+strconv.FormatInt(row.Id, 10))
			if row.Main {
				title = "Main"
				key.ID = 0
			}
			occupied[key] = true
			counts[state]++
			view.status = append(view.status, activityRow{key, title, *cmp.Or(row.Since, new(int64)), state, activityElapsed(row, state, now)})
		}
		slices.SortStableFunc(view.status, func(a, b activityRow) int {
			return cmp.Or(cmp.Compare(sessionPriority(a.state), sessionPriority(b.state)), cmp.Compare(b.since, a.since))
		})
	}
	for _, row := range visits {
		if occupied[row.sessionKey] || row.sessionKey == current {
			continue
		}
		row.Title = cmp.Or(strings.TrimSpace(titles[row.sessionKey]), strings.TrimSpace(row.Title), "New session")
		view.recent = append(view.recent, row)
		if len(view.recent) == 5 {
			break
		}
	}
	view.need = counts[api.SessionActivityStateAttention]
	for _, state := range []api.SessionActivityState{api.SessionActivityStateFailed, sessionStalledState, api.SessionActivityStateOffline, api.SessionActivityStateDone, api.SessionActivityStateRunning, api.SessionActivityStateQueued} {
		if counts[state] > 0 {
			view.dot = state
			break
		}
	}
	var labels []string
	for _, item := range []struct {
		count int
		label string
	}{
		{view.need, "needs you"}, {counts[api.SessionActivityStateRunning], "running"},
		{counts[sessionStalledState] + counts[api.SessionActivityStateOffline] + counts[api.SessionActivityStateQueued], "waiting"},
		{counts[api.SessionActivityStateDone] + counts[api.SessionActivityStateFailed], "unread"},
	} {
		if item.count > 0 {
			labels = append(labels, fmt.Sprintf("%d %s", item.count, item.label))
		}
	}
	if len(labels) > 0 {
		view.label += ": " + strings.Join(labels, ", ")
	}
	return view
}

func activityElapsed(row api.BoardAttentionSession, state api.SessionActivityState, now int64) string {
	at := row.Since
	if state == sessionStalledState {
		at = cmp.Or(row.ToolStartedAt, row.LastActivityAt)
	}
	if state != sessionStalledState && state != api.SessionActivityStateRunning && state != api.SessionActivityStateDone {
		return ""
	}
	if at == nil || now-*at < time.Minute.Milliseconds() {
		if state == api.SessionActivityStateDone {
			return "Just now"
		}
		return ""
	}
	age := time.Duration(now-*at) * time.Millisecond
	unit, count := "min", int(age.Minutes())
	if age >= time.Hour {
		unit, count = "h", int(age.Hours())
	}
	if age >= 24*time.Hour {
		unit, count = "d", int(age.Hours()/24)
	}
	elapsed := fmt.Sprintf("%d %s", count, unit)
	if state == sessionStalledState {
		return "Stalled " + elapsed
	}
	if state == api.SessionActivityStateDone {
		return elapsed + " ago"
	}
	return elapsed
}

func activityDot(tint func() core.Color) core.Node {
	return core.View{Style: core.Style{Position: core.Absolute, Top: core.Pt(3), Right: core.Pt(3), Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 4}, StyleFunc: ui.Filled(tint)}
}

func (s *workspaceShell) activityControl(cx *core.Scope, opened *core.Signal[bool], phone bool, active func() nativeRoute) core.Node {
	colors := ui.ColorsOf(cx)
	model := core.NewMemoFunc(cx, func() sessionActivityView {
		r := active()
		return sessionActivity(s.store.attention.Get(), s.store.now(), s.recents.rows.Get(), sessionKey{r.botID, r.sessionID})
	}, nil).Get
	change := func(open bool, _ base.Reason) { opened.Set(open) }
	size := core.Points(32)
	if phone {
		size = 44
	}
	face := core.View{Style: core.Style{Width: core.Pt(size), Height: core.Pt(size), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, Children: []core.Node{
		ui.Icon(lucide.Activity, 16, colors.Text),
		core.Dynamic(func(*core.Scope) core.Node {
			activity := model()
			if activity.need > 0 {
				return core.View{Style: core.Style{Position: core.Absolute, Top: core.Pt(0), Right: core.Pt(0)}, Children: []core.Node{ui.Badge{Text: strconv.Itoa(activity.need), Variant: ui.BadgeAccent}}}
			}
			switch activity.dot {
			case api.SessionActivityStateFailed:
				return activityDot(colors.Danger)
			case sessionStalledState, api.SessionActivityStateOffline:
				return activityDot(colors.Warn)
			case api.SessionActivityStateDone:
				return activityDot(colors.Up)
			case api.SessionActivityStateRunning, api.SessionActivityStateQueued:
				return activityDot(colors.Accent)
			case api.SessionActivityStateArchived, api.SessionActivityStateAttention, api.SessionActivityStateIdle:
				return nil
			}
			return nil
		}),
	}}
	content := core.Dynamic(func(cx *core.Scope) core.Node { return s.activityContent(cx, model, func() { opened.Set(false) }) })
	label := func() string { return model().label }
	tooltip := ui.Tooltip{Text: "Activity"}
	look := func() core.Style {
		return core.Style{Hover: &core.Style{Background: colors.Hover()}, FocusVisible: ui.FocusRing(cx, -2)}
	}
	style := core.Style{CornerRadius: 8, Cursor: core.CursorDefault, FlexShrink: core.NoShrink}
	if phone {
		anchor := new(core.Ref)
		return core.Group{
			base.Button{TestID: "open-activity", Ref: anchor, LabelFunc: label, Tooltip: tooltip, Children: []core.Node{face}, Style: style, StyleFunc: look, OnPress: func(core.PressEvent) { opened.Set(true) }},
			base.Sheet{TestID: "activity-sheet", Open: opened.Get, OnOpenChange: change, OnClose: anchor.Focus, CloseOnSwipe: true, Label: "Activity",
				BackdropStyle: core.Style{Background: ui.Alpha(colors.Text(), .3)}, PopupStyleFunc: func() core.Style {
					return core.Style{Background: cx.Palette().Surface, CornerRadius: ui.RadiusCard, Padding: core.Edges{Bottom: cx.Env().SafeArea().Bottom}}
				}, Children: []core.Node{content}},
		}
	}
	return base.Popover{TestID: "open-activity", Open: opened.Get, OnOpenChange: change, Placement: core.PlaceBottom, Align: core.AlignEnd, Offset: 4, Margin: 8,
		LabelFunc: label, Tooltip: tooltip, Style: style, StyleFunc: look, Trigger: face,
		PopupStyle: core.Style{Padding: core.All(0), Width: core.Pt(352)}, PopupStyleFunc: func() core.Style {
			return ui.FinOf(cx).Menu().Over(core.Style{CornerRadius: ui.RadiusCard, BorderWidth: 1})
		},
		Children: []core.Node{content}}
}

func (s *workspaceShell) activityContent(cx *core.Scope, model func() sessionActivityView, dismiss func()) core.Node {
	colors := ui.ColorsOf(cx)
	action := newViewAction(cx, s)
	mark := func(keys []sessionKey) {
		action.run(func(ctx context.Context) error {
			var problem error
			for _, key := range keys {
				problem = errors.Join(problem, s.client.doJSON(ctx, http.MethodPost, sessionPath(key.BotID, key.ID)+"/seen", nil, nil))
			}
			return problem
		}, nil)
	}
	footer := new(core.Ref)
	links := map[*core.Ref]struct{}{footer: {}}
	move := func(delta int) {
		rows := slices.SortedFunc(maps.Keys(links), func(a, b *core.Ref) int {
			if a.Before(b) {
				return -1
			}
			if b.Before(a) {
				return 1
			}
			return 0
		})
		for i, ref := range rows {
			if ref.HoldsFocus() {
				rows[(i+delta+len(rows))%len(rows)].Focus()
				return
			}
		}
		rows[0].Focus()
	}
	cx.OnKey("down", func() { move(1) })
	cx.OnKey("up", func() { move(-1) })
	initial := core.Untracked(cx, model)
	focusFooter := len(initial.status) == 0 && len(initial.recent) == 0
	focused := focusFooter
	row := func(cx *core.Scope, key sessionKey, item func() activityRow, trailing core.Node) core.Node {
		ref := new(core.Ref)
		links[ref] = struct{}{}
		cx.Cleanup(func() { delete(links, ref) })
		first := !focused
		focused = true
		name := core.NewMemo(cx, func() string { return s.botName(cx, key.BotID) }).Get
		state := core.NewMemo(cx, func() api.SessionActivityState { return item().state }).Get
		status := func() string {
			if state() == "" {
				return ""
			}
			_, _, label := sessionStatus(cx, state())
			return label
		}
		button := base.Button{Ref: ref, AutoFocus: first, LabelFunc: func() string {
			label := item().title + " · " + name()
			if text := status(); text != "" {
				label += " · " + text
			}
			return label
		}, OnPress: func(core.PressEvent) { dismiss(); s.open(key.route()) },
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Symmetric(4, 8), MinHeight: core.Pt(44), CornerRadius: 6, FlexGrow: 1, MinWidth: core.Pt(0)},
			StyleFunc: func() core.Style {
				return core.Style{Hover: &core.Style{Background: colors.Hover()}, FocusVisible: ui.FocusRing(cx, -2)}
			},
			Children: []core.Node{
				core.Dynamic(func(cx *core.Scope) core.Node {
					if state() == "" {
						return nil
					}
					return sessionStatusIcon(cx, state(), 14)
				}),
				core.View{Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
					core.Text{ContentFunc: func() string { return item().title }, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{TextOverflow: core.EllipsizeTail}), StyleFunc: func() core.Style {
						style := core.Style{Color: colors.Text()}
						if activityUnread(state()) {
							style.FontWeight = ui.Semibold
						}
						return style
					}},
					core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4}, Children: []core.Node{
						core.Dynamic(func(*core.Scope) core.Node { return botAvatar(key.BotID, name(), 14) }),
						core.Text{ContentFunc: name, MaxLines: 1, Style: ui.TypeCaption, StyleFunc: ui.Colored(colors.Muted)},
					}},
				}},
				core.Text{ContentFunc: func() string { return cmp.Or(item().text, status()) }, MaxLines: 1, Style: ui.TypeCaption, StyleFunc: ui.Colored(colors.Muted)},
			},
		}
		return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4}, Children: []core.Node{button, trailing}}
	}
	heading := func(title string, button core.Node) core.Node {
		return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, MinHeight: core.Pt(32)}, Children: []core.Node{
			core.Text{Content: title, Role: core.RoleHeader, Style: ui.TypeBody.Merge(core.Style{FontWeight: ui.Semibold})}, button,
		}}
	}
	note := func(text string) core.Node {
		return core.Text{Content: text, Style: ui.TypeCaption, StyleFunc: ui.Colored(colors.Muted)}
	}
	done := func() []sessionKey {
		var keys []sessionKey
		for _, item := range model().status {
			if item.state == api.SessionActivityStateDone {
				keys = append(keys, item.sessionKey)
			}
		}
		return keys
	}
	body := []core.Node{
		heading("Status", core.Show{
			When: func() bool { return len(done()) > 0 },
			Then: func(*core.Scope) core.Node {
				return ui.Button{Text: "Mark done as read", Variant: ui.ButtonGhost, Disabled: action.busy.Get, OnPress: func() { mark(done()) }}
			},
		}),
		action.feedback(),
		core.Dynamic(func(cx *core.Scope) core.Node {
			if problem := s.store.attentionProblem.Get(); problem != "" {
				return core.Group{note("Could not load activity: " + problem), ui.Button{Text: locales.Retry(cx), OnPress: s.store.refreshAttention}}
			}
			if s.store.attention.Get() == nil {
				return note(locales.Loading(cx))
			}
			if len(model().status) == 0 {
				return note("Nothing is running or waiting.")
			}
			return nil
		}),
		core.Each(func() []activityRow { return model().status }, func(item activityRow) sessionKey { return item.sessionKey },
			func(cx *core.Scope, item func() activityRow, _ func() int) core.Node {
				key := item().sessionKey
				seen := core.Show{
					When: func() bool { return activityUnread(item().state) },
					Then: func(*core.Scope) core.Node {
						return ui.IconButton{Icon: lucide.Check, LabelFunc: func() string { return "Mark " + item().title + " as read" }, Tooltip: func() string { return "Mark as read" }, Size: 32, IconSize: 14, Disabled: action.busy.Get, OnPress: func() { mark([]sessionKey{key}) }}
					},
				}
				return row(cx, key, item, seen)
			}),
		heading("Recently opened", core.Show{
			When: func() bool { return len(s.recents.rows.Get()) > 0 },
			Then: func(*core.Scope) core.Node {
				return ui.Button{Text: "Clear", Variant: ui.ButtonGhost, OnPress: func() { s.recents.put(nil) }}
			},
		}),
		core.Show{
			When: func() bool { return len(model().recent) == 0 },
			Then: func(*core.Scope) core.Node { return note("Sessions you open on this device appear here.") },
		},
		core.Each(func() []recentVisit { return model().recent }, func(item recentVisit) sessionKey { return item.sessionKey },
			func(cx *core.Scope, visit func() recentVisit, _ func() int) core.Node {
				key := visit().sessionKey
				remove := ui.IconButton{Icon: lucide.X, LabelFunc: func() string { return "Remove " + visit().Title + " from Recently opened" }, Tooltip: func() string { return "Remove" }, Size: 32, IconSize: 14, OnPress: func() { s.recents.remove(key) }}
				return row(cx, key, func() activityRow { return activityRow{sessionKey: key, title: visit().Title} }, remove)
			}),
	}
	return core.View{Children: []core.Node{
		core.Scroll{StyleFunc: func() core.Style {
			return core.Style{MaxHeight: core.Pt(min(424, cx.Env().Window().Height*0.65)), FlexShrink: core.Shrink(1)}
		}, Children: []core.Node{core.View{Style: core.Style{Padding: core.Symmetric(4, 12), Gap: 2}, Children: body}}},
		base.Button{Ref: footer, AutoFocus: focusFooter, TestID: "all-sessions", Label: "View all sessions", OnPress: func(core.PressEvent) { dismiss(); s.open(nativeRoute{kind: routeSessions}) },
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, MinHeight: core.Pt(44), Padding: core.Symmetric(4, 12), Borders: core.Edges{Top: 1}},
			StyleFunc: func() core.Style {
				return core.Style{BorderColor: colors.Line(), Hover: &core.Style{Background: colors.Hover()}, FocusVisible: ui.FocusRing(cx, -2)}
			},
			Children: []core.Node{core.Text{Content: "View all sessions", Style: ui.TypeBody}, ui.Icon(lucide.ChevronRight, 16, colors.Muted)}},
	}}
}

func activityUnread(state api.SessionActivityState) bool {
	return state == api.SessionActivityStateDone || state == api.SessionActivityStateFailed
}

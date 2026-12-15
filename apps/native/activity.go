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

const sidebarSessionsExpandKey = "dex-sidebar-sessions-expand"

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
	main           bool
	title          string
	parentTitle    string
	since          int64
	state          api.SessionActivityState
	text           string
	unread         bool
	activeMonitors int
}

func (r activityRow) route() nativeRoute {
	if r.main {
		return nativeRoute{kind: routeChat, botID: r.BotID}
	}
	return r.sessionKey.route()
}

type activityPillTone string

const (
	pillToneIdle    activityPillTone = "idle"
	pillToneNeeds   activityPillTone = "needs"
	pillToneRunning activityPillTone = "running"
	pillToneUnread  activityPillTone = "unread"
)

type activityPill struct {
	tone  activityPillTone
	count int
	text  string
}

type sessionActivityView struct {
	needs      []activityRow
	running    []activityRow
	unreadDone []activityRow
	status     []activityRow
	recent     []recentVisit
	need       int
	pill       activityPill
	label      string
}

func isNeedsState(state api.SessionActivityState) bool {
	switch state {
	case api.SessionActivityStateAttention,
		api.SessionActivityStateFailed,
		sessionStalledState,
		api.SessionActivityStateOffline:
		return true
	case api.SessionActivityStateDone,
		api.SessionActivityStateIdle,
		api.SessionActivityStateQueued,
		api.SessionActivityStateRunning:
		return false
	default:
		return false
	}
}

func sessionActivity(board *api.BoardAttention, now int64, visits []recentVisit, current sessionKey) sessionActivityView {
	view := sessionActivityView{
		pill:  activityPill{tone: pillToneIdle},
		label: "Sessions",
	}
	eligible := map[sessionKey]bool{}
	titles := map[sessionKey]string{}
	if board != nil {
		for _, row := range board.Recent {
			key := sessionKey{row.BotId, row.Id}
			eligible[key] = true
			titles[key] = row.Title
		}
		projected := make([]activityRow, 0, len(board.Sessions))
		for _, row := range board.Sessions {
			key := sessionKey{row.BotId, row.Id}
			titles[key] = cmp.Or(strings.TrimSpace(row.Title), titles[key])
			state := boardSessionState(row, now)
			title := cmp.Or(strings.TrimSpace(row.Title), "Session #"+strconv.FormatInt(row.Id, 10))
			if row.Main {
				title = "Main"
			}
			var parentTitle string
			if row.ParentTitle != nil {
				parentTitle = strings.TrimSpace(*row.ParentTitle)
			}
			monitors := 0
			if row.ActiveMonitors != nil {
				monitors = *row.ActiveMonitors
			}
			projected = append(projected, activityRow{
				sessionKey:     key,
				main:           row.Main,
				title:          title,
				parentTitle:    parentTitle,
				since:          *cmp.Or(row.Since, new(int64)),
				state:          state,
				text:           activityRowText(row, state, now),
				unread:         activityUnread(state),
				activeMonitors: monitors,
			})
		}
		slices.SortStableFunc(projected, func(a, b activityRow) int {
			return cmp.Or(cmp.Compare(sessionPriority(a.state), sessionPriority(b.state)), cmp.Compare(b.since, a.since))
		})

		needsKeys := map[sessionKey]bool{}
		for _, row := range projected {
			if isNeedsState(row.state) {
				view.needs = append(view.needs, row)
				needsKeys[row.sessionKey] = true
			}
		}
		for _, row := range projected {
			if needsKeys[row.sessionKey] {
				continue
			}
			if (!row.main || row.activeMonitors > 0) &&
				(row.state == api.SessionActivityStateRunning || row.state == api.SessionActivityStateQueued || row.activeMonitors > 0) {
				view.running = append(view.running, row)
			}
		}
		for _, row := range projected {
			if !row.main && row.state == api.SessionActivityStateDone && eligible[row.sessionKey] {
				view.unreadDone = append(view.unreadDone, row)
			}
		}
	}

	view.status = make([]activityRow, 0, len(view.needs)+len(view.running)+len(view.unreadDone))
	view.status = append(view.status, view.needs...)
	view.status = append(view.status, view.running...)
	view.status = append(view.status, view.unreadDone...)

	occupied := make(map[sessionKey]bool, len(view.status))
	for _, row := range view.status {
		occupied[row.sessionKey] = true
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

	view.need = len(view.needs)
	switch {
	case len(view.needs) > 0:
		view.pill = activityPill{tone: pillToneNeeds, count: len(view.needs), text: fmt.Sprintf("%d needs you", len(view.needs))}
	case len(view.running) > 0:
		view.pill = activityPill{tone: pillToneRunning, count: len(view.running), text: fmt.Sprintf("%d running", len(view.running))}
	case len(view.unreadDone) > 0:
		view.pill = activityPill{tone: pillToneUnread, count: len(view.unreadDone), text: fmt.Sprintf("%d unread", len(view.unreadDone))}
	}

	var counts []string
	if len(view.needs) > 0 {
		counts = append(counts, fmt.Sprintf("%d needs you", len(view.needs)))
	}
	if len(view.running) > 0 {
		counts = append(counts, fmt.Sprintf("%d running", len(view.running)))
	}
	if len(view.unreadDone) > 0 {
		counts = append(counts, fmt.Sprintf("%d unread", len(view.unreadDone)))
	}
	if len(counts) > 0 {
		view.label = "Sessions: " + strings.Join(counts, ", ")
	}
	return view
}

func activityRowText(row api.BoardAttentionSession, state api.SessionActivityState, now int64) string {
	monitors := 0
	if row.ActiveMonitors != nil {
		monitors = *row.ActiveMonitors
	}
	switch state {
	case api.SessionActivityStateAttention:
		return "Needs you"
	case api.SessionActivityStateRunning:
		if !row.Busy && monitors > 0 {
			if monitors == 1 {
				return "1 monitor"
			}
			return fmt.Sprintf("%d monitors", monitors)
		}
		if elapsed := activityElapsed(row, state, now); elapsed != "" {
			return elapsed
		}
		return "Running"
	case sessionStalledState:
		if elapsed := activityElapsed(row, state, now); elapsed != "" {
			return elapsed
		}
		return "Stalled"
	case api.SessionActivityStateQueued:
		return "Queued"
	case api.SessionActivityStateOffline:
		return "Offline"
	case api.SessionActivityStateDone:
		return activityElapsed(row, state, now)
	case api.SessionActivityStateFailed:
		return "Failed"
	case api.SessionActivityStateIdle:
		return "Idle"
	}
	return ""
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

type sessionsExpandPrefs struct {
	Running bool `json:"running"`
	Recent  bool `json:"recent"`
}

type liveSessionsState struct {
	model         func() sessionActivityView
	sidebarPrefs  *core.Signal[sessionsExpandPrefs]
	overlayPrefs  *core.Signal[sessionsExpandPrefs]
	needsExpanded *core.Signal[bool]
	markAction    viewAction
	savePrefs     func(sessionsExpandPrefs)
}

func newLiveSessionsState(cx *core.Scope, s *workspaceShell, active func() nativeRoute) *liveSessionsState {
	storage := cx.Storage()
	var raw string
	cx.Untrack(func() {
		raw, _ = storage.GetItem(sidebarSessionsExpandKey)
	})
	var prefs sessionsExpandPrefs
	if raw != "" {
		if json.Unmarshal([]byte(raw), &prefs) != nil {
			prefs = sessionsExpandPrefs{}
		}
	}
	model := core.NewMemoFunc(cx, func() sessionActivityView {
		r := active()
		return sessionActivity(s.store.attention.Get(), s.store.now(), s.recents.rows.Get(), sessionKey{r.botID, r.sessionID})
	}, nil).Get
	needsExpanded := core.NewSignal(cx, true)
	prevNeeds := 0
	cx.Effect(func() {
		n := len(model().needs)
		if n > 0 && prevNeeds == 0 {
			needsExpanded.Set(true)
		}
		prevNeeds = n
	})
	return &liveSessionsState{
		model:         model,
		sidebarPrefs:  core.NewSignal(cx, prefs),
		overlayPrefs:  core.NewSignal(cx, sessionsExpandPrefs{Running: true, Recent: true}),
		needsExpanded: needsExpanded,
		markAction:    newViewAction(cx, s),
		savePrefs: func(next sessionsExpandPrefs) {
			if data, err := json.Marshal(next); err == nil {
				_ = storage.SetItem(sidebarSessionsExpandKey, string(data))
			}
		},
	}
}

func (st *liveSessionsState) toggleGroup(variant liveSessionsVariant, group string) {
	if variant == liveSessionsSidebar {
		next := st.sidebarPrefs.GetUntracked()
		switch group {
		case "running":
			next.Running = !next.Running
		case "recent":
			next.Recent = !next.Recent
		}
		st.sidebarPrefs.Set(next)
		st.savePrefs(next)
		return
	}
	next := st.overlayPrefs.GetUntracked()
	switch group {
	case "running":
		next.Running = !next.Running
	case "recent":
		next.Recent = !next.Recent
	}
	st.overlayPrefs.Set(next)
}

func (st *liveSessionsState) markRead(client *workspaceClient, keys []sessionKey) {
	if len(keys) == 0 {
		return
	}
	st.markAction.run(func(ctx context.Context) error {
		var problem error
		for _, key := range keys {
			problem = errors.Join(problem, client.doJSON(ctx, http.MethodPost, sessionPath(key.BotID, key.ID)+"/seen", nil, nil))
		}
		return problem
	}, nil)
}

type liveSessionsVariant uint8

const (
	liveSessionsSidebar liveSessionsVariant = iota
	liveSessionsOverlay
)

type liveSessionsNav struct {
	links   map[*core.Ref]struct{}
	focused bool
}

func (n *liveSessionsNav) register(cx *core.Scope) (ref *core.Ref, autoFocus bool) {
	if n == nil {
		return nil, false
	}
	ref = new(core.Ref)
	n.links[ref] = struct{}{}
	cx.Cleanup(func() { delete(n.links, ref) })
	autoFocus = !n.focused
	n.focused = true
	return ref, autoFocus
}

func (s *workspaceShell) liveSessionsList(
	cx *core.Scope,
	variant liveSessionsVariant,
	touch bool,
	state *liveSessionsState,
	active func() nativeRoute,
	onNavigate func(),
	nav *liveSessionsNav,
) core.Node {
	colors := ui.ColorsOf(cx)
	prefix := "sidebar-sessions"
	if variant == liveSessionsOverlay {
		prefix = "overlay-sessions"
	}
	model := state.model
	prefs := func() sessionsExpandPrefs {
		if variant == liveSessionsSidebar {
			return state.sidebarPrefs.Get()
		}
		return state.overlayPrefs.Get()
	}

	actionSize := core.Points(28)
	actionIcon := core.Points(14)
	rowMinHeight := core.Points(36)
	if variant == liveSessionsOverlay {
		rowMinHeight = 44
		actionSize = 32
		if touch {
			actionSize = 44
			actionIcon = 16
		}
	} else if touch {
		rowMinHeight = 44
		actionSize = 44
		actionIcon = 16
	}

	groupBtnStyle := core.Style{
		Direction:    core.Row,
		AlignItems:   core.AlignCenter,
		Gap:          6,
		FlexGrow:     1,
		MinWidth:     core.Pt(0),
		MinHeight:    core.Pt(28),
		Padding:      core.Symmetric(2, 6),
		CornerRadius: 6,
		Cursor:       core.CursorDefault,
	}
	if touch {
		groupBtnStyle.MinHeight = core.Pt(36)
	}
	hoverLook := func() core.Style {
		return core.Style{Hover: &core.Style{Background: colors.Hover()}, FocusVisible: ui.FocusRing(cx, -2)}
	}
	countPill := func(count func() int, fg func() core.Color, bg func() core.Color) core.Node {
		return core.View{
			Style: core.Style{
				Padding:        core.Symmetric(1, 6),
				CornerRadius:   999,
				FlexShrink:     core.NoShrink,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
			},
			StyleFunc: ui.Filled(bg),
			Children: []core.Node{
				core.Text{
					ContentFunc: func() string { return strconv.Itoa(count()) },
					Style:       ui.TypeCaption.Merge(core.Style{FontWeight: ui.Medium}),
					StyleFunc:   ui.Colored(fg),
				},
			},
		}
	}
	groupDot := func(tint func() core.Color) core.Node {
		return core.View{
			Style:     core.Style{Width: core.Pt(6), Height: core.Pt(6), CornerRadius: 3, FlexShrink: core.NoShrink},
			StyleFunc: ui.Filled(tint),
		}
	}
	chevronIcon := func(open func() bool) core.Node {
		return core.Dynamic(func(*core.Scope) core.Node {
			if open() {
				return ui.Icon(lucide.ChevronDown, 14, colors.Muted)
			}
			return ui.Icon(lucide.ChevronRight, 14, colors.Muted)
		})
	}
	note := func(text string) core.Node {
		return core.Text{
			Content:   text,
			Style:     ui.TypeCaption.Merge(core.Style{Padding: core.Symmetric(4, 8)}),
			StyleFunc: ui.Colored(colors.Muted),
		}
	}

	botMeta := func(botID string, name func() string, parentTitle func() string) core.Node {
		return core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, MinWidth: core.Pt(0)},
			Children: []core.Node{
				core.Dynamic(func(*core.Scope) core.Node { return botAvatar(botID, name(), 14) }),
				core.Text{ContentFunc: name, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{TextOverflow: core.EllipsizeTail, FlexShrink: core.Shrink(1)}), StyleFunc: ui.Colored(colors.Muted)},
				core.Show{
					When: func() bool { return parentTitle != nil && parentTitle() != "" },
					Then: func(*core.Scope) core.Node {
						return core.Group{
							core.Text{Content: "·", Style: ui.TypeCaption, StyleFunc: ui.Colored(colors.Muted)},
							core.Text{ContentFunc: parentTitle, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{TextOverflow: core.EllipsizeTail, FlexShrink: core.Shrink(1)}), StyleFunc: ui.Colored(colors.Muted)},
						}
					},
				},
			},
		}
	}

	renderSessionRow := func(rowCx *core.Scope, item func() activityRow, showMarkRead bool) core.Node {
		key := item().sessionKey
		ref, autoFocus := nav.register(rowCx)
		name := func() string { return s.botName(rowCx, key.BotID) }
		rowBtn := base.Button{
			TestID:    fmt.Sprintf("%s-row-%s-%d", prefix, key.BotID, key.ID),
			Ref:       ref,
			AutoFocus: autoFocus,
			LabelFunc: func() string {
				cur := item()
				_, _, statusLabel := sessionStatus(rowCx, cur.state)
				return cur.title + ", " + statusLabel + " · " + name()
			},
			Selected: func() bool { return item().route() == active() },
			OnPress: func(core.PressEvent) {
				if onNavigate != nil {
					onNavigate()
				}
				s.open(item().route())
			},
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          8,
				Padding:      core.Symmetric(4, 8),
				MinHeight:    core.Pt(rowMinHeight),
				CornerRadius: 6,
				FlexGrow:     1,
				MinWidth:     core.Pt(0),
				Cursor:       core.CursorDefault,
			},
			StyleFunc: func() core.Style {
				st := core.Style{Hover: &core.Style{Background: colors.Hover()}, FocusVisible: ui.FocusRing(cx, -2)}
				if item().route() == active() {
					st.Background = colors.Surface()
					st.Borders = core.All(1)
					st.BorderColor = colors.Line()
				}
				return st
			},
			Children: []core.Node{
				core.Dynamic(func(iconCx *core.Scope) core.Node {
					return sessionStatusIcon(iconCx, item().state, 14)
				}),
				core.View{Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
					core.Text{
						ContentFunc: func() string { return item().title },
						MaxLines:    1,
						Style:       ui.TypeBody.Merge(core.Style{TextOverflow: core.EllipsizeTail}),
						StyleFunc: func() core.Style {
							st := core.Style{Color: colors.Text()}
							if item().unread {
								st.FontWeight = ui.Semibold
							}
							return st
						},
					},
					botMeta(key.BotID, name, func() string { return item().parentTitle }),
				}},
				core.Text{ContentFunc: func() string { return item().text }, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{FlexShrink: core.NoShrink}), StyleFunc: ui.Colored(colors.Muted)},
			},
		}
		var trailing core.Node
		if showMarkRead {
			trailing = core.Show{
				When: func() bool { return item().unread },
				Then: func(*core.Scope) core.Node {
					return ui.IconButton{
						TestID:    fmt.Sprintf("%s-mark-read-%s-%d", prefix, key.BotID, key.ID),
						Icon:      lucide.Check,
						LabelFunc: func() string { return "Mark " + item().title + " as read" },
						Tooltip:   func() string { return "Mark as read" },
						Size:      actionSize,
						IconSize:  actionIcon,
						Disabled:  state.markAction.busy.Get,
						OnPress:   func() { state.markRead(s.client, []sessionKey{key}) },
					}
				},
			}
		}
		return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 2}, Children: []core.Node{rowBtn, trailing}}
	}

	renderRecentRow := func(rowCx *core.Scope, visit func() recentVisit) core.Node {
		key := visit().sessionKey
		ref, autoFocus := nav.register(rowCx)
		name := func() string { return s.botName(rowCx, key.BotID) }
		rowBtn := base.Button{
			TestID:    fmt.Sprintf("%s-recent-%s-%d", prefix, key.BotID, key.ID),
			Ref:       ref,
			AutoFocus: autoFocus,
			LabelFunc: func() string { return visit().Title + " · " + name() },
			Selected:  func() bool { return key.route() == active() },
			OnPress: func(core.PressEvent) {
				if onNavigate != nil {
					onNavigate()
				}
				s.open(key.route())
			},
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          8,
				Padding:      core.Symmetric(4, 8),
				MinHeight:    core.Pt(rowMinHeight),
				CornerRadius: 6,
				FlexGrow:     1,
				MinWidth:     core.Pt(0),
				Cursor:       core.CursorDefault,
			},
			StyleFunc: func() core.Style {
				st := core.Style{Hover: &core.Style{Background: colors.Hover()}, FocusVisible: ui.FocusRing(cx, -2)}
				if key.route() == active() {
					st.Background = colors.Surface()
					st.Borders = core.All(1)
					st.BorderColor = colors.Line()
				}
				return st
			},
			Children: []core.Node{
				core.View{Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
					core.Text{ContentFunc: func() string { return visit().Title }, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{TextOverflow: core.EllipsizeTail}), StyleFunc: ui.Colored(colors.Text)},
					botMeta(key.BotID, name, nil),
				}},
			},
		}
		removeBtn := ui.IconButton{
			TestID:    fmt.Sprintf("%s-remove-%s-%d", prefix, key.BotID, key.ID),
			Icon:      lucide.X,
			LabelFunc: func() string { return "Remove " + visit().Title + " from Recent" },
			Tooltip:   func() string { return "Remove" },
			Size:      actionSize,
			IconSize:  actionIcon,
			OnPress:   func() { s.recents.remove(key) },
		}
		return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 2}, Children: []core.Node{rowBtn, removeBtn}}
	}

	return core.View{
		Style: core.Style{Gap: 4},
		Children: []core.Node{
			core.Dynamic(func(fbCx *core.Scope) core.Node {
				if problem := s.store.attentionProblem.Get(); problem != "" {
					return core.View{
						Style: core.Style{Padding: core.Symmetric(4, 8), Gap: 6},
						Children: []core.Node{
							note("Could not load sessions: " + problem),
							ui.Button{Text: locales.Retry(fbCx), Variant: ui.ButtonGhost, OnPress: s.store.refreshAttention},
						},
					}
				}
				if s.store.attention.Get() == nil && variant == liveSessionsOverlay {
					return note(locales.Loading(fbCx))
				}
				return nil
			}),
			state.markAction.feedback(),

			// 1. Needs you: only rendered when > 0, auto-expanded.
			core.Show{
				When: func() bool { return len(model().needs) > 0 },
				Then: func(*core.Scope) core.Node {
					return core.View{
						Style: core.Style{Gap: 2},
						Children: []core.Node{
							base.Button{
								TestID:    prefix + "-needs",
								Label:     "Needs you",
								Style:     groupBtnStyle,
								StyleFunc: hoverLook,
								OnPress:   func(core.PressEvent) { state.needsExpanded.Set(!state.needsExpanded.GetUntracked()) },
								Children: []core.Node{
									chevronIcon(state.needsExpanded.Get),
									groupDot(colors.Warn),
									core.Text{Content: "Needs you", Style: ui.TypeCaption.Merge(core.Style{FontWeight: ui.Medium, FlexGrow: 1}), StyleFunc: ui.Colored(colors.Text)},
									countPill(func() int { return len(model().needs) }, colors.Warn, func() core.Color { return ui.Alpha(colors.Warn(), 0.14) }),
								},
							},
							core.Show{
								When: state.needsExpanded.Get,
								Then: func(*core.Scope) core.Node {
									return core.Each(
										func() []activityRow { return model().needs },
										func(item activityRow) sessionKey { return item.sessionKey },
										func(rowCx *core.Scope, item func() activityRow, _ func() int) core.Node {
											return renderSessionRow(rowCx, item, true)
										},
									)
								},
							},
						},
					}
				},
			},

			// 2. Running: only rendered when > 0, collapsed by default in sidebar.
			core.Show{
				When: func() bool { return len(model().running) > 0 },
				Then: func(*core.Scope) core.Node {
					return core.View{
						Style: core.Style{Gap: 2},
						Children: []core.Node{
							base.Button{
								TestID:    prefix + "-running",
								Label:     "Running",
								Style:     groupBtnStyle,
								StyleFunc: hoverLook,
								OnPress:   func(core.PressEvent) { state.toggleGroup(variant, "running") },
								Children: []core.Node{
									chevronIcon(func() bool { return prefs().Running }),
									groupDot(colors.Accent),
									core.Text{Content: "Running", Style: ui.TypeCaption.Merge(core.Style{FontWeight: ui.Medium, FlexGrow: 1}), StyleFunc: ui.Colored(colors.Muted)},
									countPill(func() int { return len(model().running) }, colors.Muted, func() core.Color { return ui.Alpha(colors.Text(), 0.08) }),
								},
							},
							core.Show{
								When: func() bool { return prefs().Running },
								Then: func(*core.Scope) core.Node {
									return core.Each(
										func() []activityRow { return model().running },
										func(item activityRow) sessionKey { return item.sessionKey },
										func(rowCx *core.Scope, item func() activityRow, _ func() int) core.Node {
											return renderSessionRow(rowCx, item, false)
										},
									)
								},
							},
						},
					}
				},
			},

			// 3. Recent: always present, collapsed by default in sidebar.
			core.View{
				Style: core.Style{Gap: 2},
				Children: []core.Node{
					core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4},
						Children: []core.Node{
							base.Button{
								TestID:    prefix + "-recent",
								Label:     "Recent",
								Style:     groupBtnStyle,
								StyleFunc: hoverLook,
								OnPress:   func(core.PressEvent) { state.toggleGroup(variant, "recent") },
								Children: []core.Node{
									chevronIcon(func() bool { return prefs().Recent }),
									core.Show{
										When: func() bool { return len(model().unreadDone) > 0 },
										Then: func(*core.Scope) core.Node { return groupDot(colors.Up) },
									},
									core.Text{Content: "Recent", Style: ui.TypeCaption.Merge(core.Style{FontWeight: ui.Medium, FlexGrow: 1}), StyleFunc: ui.Colored(colors.Muted)},
									core.Show{
										When: func() bool { return len(model().unreadDone) > 0 },
										Then: func(*core.Scope) core.Node {
											return countPill(func() int { return len(model().unreadDone) }, colors.Up, func() core.Color { return ui.Alpha(colors.Up(), 0.14) })
										},
									},
								},
							},
							core.Show{
								When: func() bool { return prefs().Recent && len(model().unreadDone) > 0 },
								Then: func(*core.Scope) core.Node {
									return ui.Button{
										TestID:   prefix + "-mark-read",
										Text:     "Mark read",
										Variant:  ui.ButtonGhost,
										Disabled: state.markAction.busy.Get,
										OnPress: func() {
											rows := model().unreadDone
											keys := make([]sessionKey, len(rows))
											for i, item := range rows {
												keys[i] = item.sessionKey
											}
											state.markRead(s.client, keys)
										},
									}
								},
							},
						},
					},
					core.Show{
						When: func() bool { return prefs().Recent },
						Then: func(recentCx *core.Scope) core.Node {
							children := []core.Node{
								core.Each(
									func() []activityRow { return model().unreadDone },
									func(item activityRow) sessionKey { return item.sessionKey },
									func(rowCx *core.Scope, item func() activityRow, _ func() int) core.Node {
										return renderSessionRow(rowCx, item, true)
									},
								),
								core.Each(
									func() []recentVisit { return model().recent },
									func(item recentVisit) sessionKey { return item.sessionKey },
									func(rowCx *core.Scope, visit func() recentVisit, _ func() int) core.Node {
										return renderRecentRow(rowCx, visit)
									},
								),
								core.Show{
									When: func() bool {
										v := model()
										return len(v.unreadDone) == 0 && len(v.recent) == 0
									},
									Then: func(*core.Scope) core.Node { return note("No recent sessions yet.") },
								},
							}
							if variant == liveSessionsSidebar {
								children = append(children, base.Button{
									TestID: "sidebar-all-sessions",
									Label:  locales.AllSessions(recentCx),
									OnPress: func(core.PressEvent) {
										if onNavigate != nil {
											onNavigate()
										}
										s.open(nativeRoute{kind: routeSessions})
									},
									Style: core.Style{
										Direction:      core.Row,
										AlignItems:     core.AlignCenter,
										JustifyContent: core.JustifySpaceBetween,
										MinHeight:      core.Pt(28),
										Padding:        core.Symmetric(2, 8),
										CornerRadius:   6,
										Cursor:         core.CursorDefault,
									},
									StyleFunc: hoverLook,
									Children: []core.Node{
										core.Text{Content: locales.AllSessions(recentCx), Style: ui.TypeCaption.Merge(core.Style{FontWeight: ui.Medium}), StyleFunc: ui.Colored(colors.Muted)},
										ui.Icon(lucide.ChevronRight, 14, colors.Muted),
									},
								})
							}
							return core.View{Style: core.Style{Gap: 2}, Children: children}
						},
					},
				},
			},
		},
	}
}

func (s *workspaceShell) activityControl(cx *core.Scope, opened *core.Signal[bool], phone bool, active func() nativeRoute, state *liveSessionsState) core.Node {
	colors := ui.ColorsOf(cx)
	model := state.model
	change := func(open bool, _ base.Reason) { opened.Set(open) }
	idleSize := core.Points(32)
	if phone {
		idleSize = 44
	}
	face := core.Dynamic(func(*core.Scope) core.Node {
		pill := model().pill
		if pill.tone == pillToneIdle {
			return core.View{
				Style:    core.Style{Width: core.Pt(idleSize), Height: core.Pt(idleSize), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
				Children: []core.Node{ui.Icon(lucide.Activity, 16, colors.Muted)},
			}
		}
		var dotTint, textTint, bgTint func() core.Color
		var toneText string
		switch pill.tone {
		case pillToneIdle:
			return nil
		case pillToneNeeds:
			dotTint = colors.Warn
			textTint = colors.Warn
			bgTint = func() core.Color { return ui.Alpha(colors.Warn(), 0.14) }
			toneText = "Needs you"
		case pillToneRunning:
			dotTint = colors.Accent
			textTint = colors.Text
			bgTint = func() core.Color { return ui.Alpha(colors.Text(), 0.08) }
			toneText = "Running"
		case pillToneUnread:
			dotTint = colors.Up
			textTint = colors.Up
			bgTint = func() core.Color { return ui.Alpha(colors.Up(), 0.14) }
			toneText = "Unread"
		}
		pillHeight := core.Points(28)
		if phone {
			pillHeight = 32
		}
		children := []core.Node{
			core.View{
				Style:     core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4, FlexShrink: core.NoShrink},
				StyleFunc: ui.Filled(dotTint),
			},
			core.Text{
				Content:   strconv.Itoa(pill.count),
				Style:     ui.TypeCaption.Merge(core.Style{FontWeight: ui.Medium}),
				StyleFunc: ui.Colored(textTint),
			},
		}
		if !phone {
			children = append(children, core.Text{
				Content:   toneText,
				Style:     ui.TypeCaption.Merge(core.Style{FontWeight: ui.Medium}),
				StyleFunc: ui.Colored(textTint),
			})
		}
		return core.View{
			Style: core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				Gap:            6,
				Height:         core.Pt(pillHeight),
				Padding:        core.Symmetric(0, 8),
				CornerRadius:   999,
			},
			StyleFunc: ui.Filled(bgTint),
			Children:  children,
		}
	})
	dismiss := func() { opened.Set(false) }
	content := core.Dynamic(func(overlayCx *core.Scope) core.Node {
		footer := new(core.Ref)
		initial := core.Untracked(overlayCx, model)
		focusFooter := len(initial.status) == 0 && len(initial.recent) == 0
		nav := &liveSessionsNav{
			links:   map[*core.Ref]struct{}{footer: {}},
			focused: focusFooter,
		}
		move := func(delta int) {
			rows := slices.SortedFunc(maps.Keys(nav.links), func(a, b *core.Ref) int {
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
		overlayCx.OnKey("down", func() { move(1) })
		overlayCx.OnKey("up", func() { move(-1) })
		return core.View{Children: []core.Node{
			core.Scroll{
				StyleFunc: func() core.Style {
					return core.Style{MaxHeight: core.Pt(min(424, overlayCx.Env().Window().Height*0.65)), FlexShrink: core.Shrink(1)}
				},
				Children: []core.Node{
					core.View{
						Style:    core.Style{Padding: core.Symmetric(6, 8)},
						Children: []core.Node{s.liveSessionsList(overlayCx, liveSessionsOverlay, phone, state, active, dismiss, nav)},
					},
				},
			},
			base.Button{
				Ref:       footer,
				AutoFocus: focusFooter,
				TestID:    "all-sessions",
				Label:     "View all sessions",
				OnPress: func(core.PressEvent) {
					dismiss()
					s.open(nativeRoute{kind: routeSessions})
				},
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					MinHeight:      core.Pt(44),
					Padding:        core.Symmetric(4, 12),
					Borders:        core.Edges{Top: 1},
					Cursor:         core.CursorDefault,
				},
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: colors.Line(), Hover: &core.Style{Background: colors.Hover()}, FocusVisible: ui.FocusRing(overlayCx, -2)}
				},
				Children: []core.Node{
					core.Text{Content: "View all sessions", Style: ui.TypeBody},
					ui.Icon(lucide.ChevronRight, 16, colors.Muted),
				},
			},
		}}
	})
	label := func() string { return model().label }
	tooltip := ui.Tooltip{Text: "Sessions"}
	look := func() core.Style {
		return core.Style{Hover: &core.Style{Background: colors.Hover()}, FocusVisible: ui.FocusRing(cx, -2)}
	}
	style := core.Style{CornerRadius: 999, Cursor: core.CursorDefault, FlexShrink: core.NoShrink}
	if phone {
		anchor := new(core.Ref)
		return core.Group{
			base.Button{TestID: "open-activity", Ref: anchor, LabelFunc: label, Tooltip: tooltip, Children: []core.Node{face}, Style: style, StyleFunc: look, OnPress: func(core.PressEvent) { opened.Set(true) }},
			base.Sheet{TestID: "activity-sheet", Open: opened.Get, OnOpenChange: change, OnClose: anchor.Focus, CloseOnSwipe: true, Label: "Live sessions",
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

func activityUnread(state api.SessionActivityState) bool {
	return state == api.SessionActivityStateDone || state == api.SessionActivityStateFailed
}

package main

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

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

type recentRow struct {
	recentVisit
	disambiguator string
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
	disambiguator  string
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
	targets    []activityTarget
	heldNote   string
	running    []activityRow
	unreadDone []activityRow
	status     []activityRow
	recent     []recentRow
	need       int
	pill       activityPill
	label      string
}

type activityTarget struct {
	id, title, detail string
	route             nativeRoute
}

func sessionActivity(board *api.BoardAttention, held *api.ListHeldEvents200JSONResponse, now int64, visits []recentVisit, current sessionKey) sessionActivityView {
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
			if sessionWaits(row) {
				state = api.SessionActivityStateAttention
			}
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

		for _, row := range projected {
			switch {
			case row.state == api.SessionActivityStateAttention:
				view.needs = append(view.needs, row)
			case (!row.main || row.activeMonitors > 0) && (row.state == api.SessionActivityStateRunning || row.state == api.SessionActivityStateQueued || row.state == sessionStalledState || row.state == api.SessionActivityStateOffline || row.activeMonitors > 0):
				view.running = append(view.running, row)
			case row.state == api.SessionActivityStateFailed || (!row.main && row.state == api.SessionActivityStateDone && eligible[row.sessionKey]):
				view.unreadDone = append(view.unreadDone, row)
			}
		}
		if board.TaskAttention != nil {
			for _, task := range *board.TaskAttention {
				view.targets = append(view.targets, activityTarget{"task-" + task.Key, task.Title, task.Key, nativeRoute{kind: routeTask, taskKey: task.Key}})
			}
		}
		for _, a := range board.Automations {
			if !a.Setup {
				continue
			}
			target := workspaceWebRoute("/b/" + a.BotId + "/bot")
			if a.TargetSessionId != nil {
				target = sessionKey{a.BotId, *a.TargetSessionId}.route()
			}
			view.targets = append(view.targets, activityTarget{"setup-" + a.Id, a.Name, "Configure", target})
		}
	}
	if held != nil {
		for _, e := range held.Events {
			view.targets = append(view.targets, activityTarget{"held-" + e.Id, cmp.Or(e.Content, e.EventType), "Decide on Board", nativeRoute{kind: routeBoard}})
		}
		if int64(len(held.Events)) < held.Total {
			view.heldNote = fmt.Sprintf("Held events: latest %d of %d", len(held.Events), held.Total)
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
	recentLimit := max(0, 5-len(view.unreadDone))
	for _, row := range visits {
		if len(view.recent) >= recentLimit {
			break
		}
		if occupied[row.sessionKey] || row.sessionKey == current {
			continue
		}
		row.Title = cmp.Or(strings.TrimSpace(titles[row.sessionKey]), strings.TrimSpace(row.Title), "New session")
		view.recent = append(view.recent, recentRow{recentVisit: row})
	}

	// Same-title Sessions on one Bot show #id in the subtitle so each row is distinct.
	titleCounts := map[string]map[string]int{}
	countTitle := func(botID, title string) {
		if titleCounts[botID] == nil {
			titleCounts[botID] = map[string]int{}
		}
		titleCounts[botID][title]++
	}
	for _, row := range view.unreadDone {
		countTitle(row.BotID, row.title)
	}
	for _, row := range view.recent {
		countTitle(row.BotID, row.Title)
	}
	for i := range view.unreadDone {
		if titleCounts[view.unreadDone[i].BotID][view.unreadDone[i].title] > 1 {
			view.unreadDone[i].disambiguator = "#" + strconv.FormatInt(view.unreadDone[i].ID, 10)
		}
	}
	for i := range view.recent {
		if titleCounts[view.recent[i].BotID][view.recent[i].Title] > 1 {
			view.recent[i].disambiguator = "#" + strconv.FormatInt(view.recent[i].ID, 10)
		}
	}

	view.need, _ = workspaceCounts(board, held)
	switch {
	case view.need > 0:
		view.pill = activityPill{tone: pillToneNeeds, count: view.need, text: fmt.Sprintf("%d needs you", view.need)}
	case len(view.running) > 0:
		view.pill = activityPill{tone: pillToneRunning, count: len(view.running), text: fmt.Sprintf("%d running", len(view.running))}
	case len(view.unreadDone) > 0:
		view.pill = activityPill{tone: pillToneUnread, count: len(view.unreadDone), text: fmt.Sprintf("%d unread", len(view.unreadDone))}
	}

	var counts []string
	if view.need > 0 {
		counts = append(counts, fmt.Sprintf("%d needs you", view.need))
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

func compactAgo(at, now int64) string {
	minutes := int(math.Round(float64(now-at) / 60_000))
	if minutes < 1 {
		return "now"
	}
	if minutes < 60 {
		return strconv.Itoa(minutes) + "m"
	}
	hours := int(math.Round(float64(minutes) / 60))
	if hours < 24 {
		return strconv.Itoa(hours) + "h"
	}
	return strconv.Itoa(int(math.Round(float64(hours)/24))) + "d"
}

func activityRowText(row api.BoardAttentionSession, state api.SessionActivityState, now int64) string {
	monitors := 0
	if row.ActiveMonitors != nil {
		monitors = *row.ActiveMonitors
	}
	monitorText := fmt.Sprintf("%d monitors", monitors)
	if monitors == 1 {
		monitorText = "1 monitor"
	}
	since := "now"
	if row.Since != nil {
		since = compactAgo(*row.Since, now)
	}
	silent := cmp.Or(row.ToolStartedAt, row.LastActivityAt)
	switch state {
	case api.SessionActivityStateAttention:
		return "Needs you"
	case api.SessionActivityStateRunning:
		if !row.Busy && monitors > 0 {
			return monitorText
		}
		if since == "now" {
			return ""
		}
		return since
	case sessionStalledState:
		if silent == nil {
			return "Stalled"
		}
		return "Stalled " + compactAgo(*silent, now)
	case api.SessionActivityStateQueued:
		return "Queued"
	case api.SessionActivityStateOffline:
		return "Offline"
	case api.SessionActivityStateDone:
		if !row.Busy && monitors > 0 {
			return monitorText
		}
		return since
	case api.SessionActivityStateFailed:
		return "Failed"
	case api.SessionActivityStateIdle:
		return "Idle"
	}
	return ""
}

type sessionsExpandPrefs struct {
	Running bool `json:"running"`
	Recent  bool `json:"recent"`
}

type liveSessionsState struct {
	model         func() sessionActivityView
	prefs         *core.Signal[sessionsExpandPrefs]
	needsExpanded *core.Signal[bool]
	markAction    viewAction
}

func newLiveSessionsState(cx *core.Scope, s *workspaceShell, active func() nativeRoute, tabs func() bool) *liveSessionsState {
	model := core.NewMemoFunc(cx, func() sessionActivityView {
		var current sessionKey
		if tabs() {
			r := active()
			current = sessionKey{r.botID, r.sessionID}
		}
		return sessionActivity(s.store.attention.Get(), s.store.held.Get(), s.store.now(), s.recents.rows.Get(), current)
	}, nil).Get
	needsExpanded := core.NewSignal(cx, true)
	prevNeeds := 0
	cx.Effect(func() {
		n := model().need
		if n > 0 && prevNeeds == 0 {
			needsExpanded.Set(true)
		}
		prevNeeds = n
	})
	return &liveSessionsState{
		model:         model,
		prefs:         core.NewSignal(cx, sessionsExpandPrefs{Running: true, Recent: true}),
		needsExpanded: needsExpanded,
		markAction:    newViewAction(cx, s),
	}
}

func (st *liveSessionsState) toggleGroup(group string) {
	next := st.prefs.GetUntracked()
	switch group {
	case "running":
		next.Running = !next.Running
	case "recent":
		next.Recent = !next.Recent
	}
	st.prefs.Set(next)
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

// Keep the reusable activity renderer available to the compact sessions popover.
var (
	_ = (*liveSessionsState).toggleGroup
	_ = (*liveSessionsState).markRead
	_ = (*liveSessionsNav).register
	_ = (*workspaceShell).liveSessionsList
	_ = (*workspaceShell).activityContent
	_ = (*workspaceShell).activityControl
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
	state *liveSessionsState,
	active func() nativeRoute,
	nav *liveSessionsNav,
) core.Node {
	colors := ui.ColorsOf(cx)
	const prefix = "overlay-sessions"
	model := state.model
	prefs := state.prefs.Get

	sizes := shellSizes(cx)
	actionSize, rowMinHeight := sizes.Target, sizes.RowMin
	actionIcon := core.Points(14)
	if touchPlatform(cx) {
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
	if touchPlatform(cx) {
		groupBtnStyle.MinHeight = core.Pt(actionSize)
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

	botMeta := func(botID string, name func() string, suffix func() string) core.Node {
		return core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, MinWidth: core.Pt(0)},
			Children: []core.Node{
				core.Dynamic(func(*core.Scope) core.Node { return botAvatar(botID, name(), 14) }),
				core.Text{
					ContentFunc: name,
					MaxLines:    1,
					Style:       ui.TypeCaption.Merge(core.Style{TextOverflow: core.EllipsizeTail, FlexShrink: core.NoShrink}),
					StyleFunc:   ui.Colored(colors.Muted),
				},
				core.Show{
					When: func() bool { return suffix != nil && suffix() != "" },
					Then: func(*core.Scope) core.Node {
						return core.Group{
							core.Text{Content: "·", Style: ui.TypeCaption.Merge(core.Style{FlexShrink: core.NoShrink}), StyleFunc: ui.Colored(colors.Muted)},
							core.Text{ContentFunc: suffix, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{TextOverflow: core.EllipsizeTail, FlexShrink: core.Shrink(1)}), StyleFunc: ui.Colored(colors.Muted)},
						}
					},
				},
			},
		}
	}

	renderSessionRow := func(rowCx *core.Scope, item func() activityRow, group string, showMarkRead bool) core.Node {
		key := item().sessionKey
		ref, autoFocus := nav.register(rowCx)
		name := func() string { return s.botName(rowCx, key.BotID) }
		suffix := func() string {
			cur := item()
			if group == "recent" {
				return cur.disambiguator
			}
			return cur.parentTitle
		}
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
				core.View{Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
					core.Text{
						ContentFunc: func() string { return item().title },
						MaxLines:    1,
						Style:       ui.TypeBody.Merge(core.Style{TextOverflow: core.EllipsizeTail}),
						StyleFunc: func() core.Style {
							st := core.Style{Color: colors.Text()}
							if group == "needs" || (showMarkRead && item().unread) {
								st.FontWeight = ui.Semibold
							}
							return st
						},
					},
					botMeta(key.BotID, name, suffix),
				}},
				core.Dynamic(func(statusCx *core.Scope) core.Node {
					cur := item()
					switch group {
					case "needs":
						return core.Text{Content: cur.text, MaxLines: 1, Style: ui.TypeCaption, StyleFunc: ui.Colored(colors.Warn)}
					case "running":
						if cur.text != "" {
							return core.Text{Content: cur.text, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{FlexShrink: core.NoShrink}), StyleFunc: ui.Colored(colors.Muted)}
						}
						return sessionStatusIcon(statusCx, api.SessionActivityStateRunning, 12)
					default:
						dot, text := colors.Up, colors.Muted
						if cur.state == api.SessionActivityStateFailed {
							dot, text = func() core.Color { return statusCx.Palette().Colors["dangerSolid"] }, colors.Danger
						}
						return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, FlexShrink: core.NoShrink},
							Children: []core.Node{
								core.Text{Content: cur.text, MaxLines: 1, Style: ui.TypeCaption, StyleFunc: ui.Colored(text)},
								groupDot(dot),
							},
						}
					}
				}),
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

	renderRecentRow := func(rowCx *core.Scope, visit func() recentRow) core.Node {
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
					botMeta(key.BotID, name, func() string { return visit().disambiguator }),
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
				if s.store.attention.Get() == nil {
					return note(locales.Loading(fbCx))
				}
				return nil
			}),
			state.markAction.feedback(),

			// 1. Needs you: only rendered when > 0, auto-expanded.
			core.Show{
				When: func() bool { return model().need > 0 },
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
									groupDot(func() core.Color { return cx.Palette().Colors["warningSolid"] }),
									core.Text{Content: "Needs you", Style: ui.TypeCaption.Merge(core.Style{FontWeight: ui.Medium, FlexGrow: 1}), StyleFunc: ui.Colored(colors.Text)},
									countPill(func() int { return model().need }, colors.Warn, func() core.Color { return ui.Alpha(colors.Warn(), 0.14) }),
								},
							},
							core.Show{
								When: state.needsExpanded.Get,
								Then: func(*core.Scope) core.Node {
									return core.View{Style: core.Style{Gap: 2}, Children: []core.Node{
										core.Each(func() []activityRow { return model().needs },
											func(item activityRow) sessionKey { return item.sessionKey },
											func(rowCx *core.Scope, item func() activityRow, _ func() int) core.Node {
												return renderSessionRow(rowCx, item, "needs", true)
											},
										),
										core.Each(func() []activityTarget { return model().targets }, func(t activityTarget) string { return t.id }, func(rowCx *core.Scope, item func() activityTarget, _ func() int) core.Node {
											ref, focus := nav.register(rowCx)
											selected := func() bool { return item().route.kind == routeTask && item().route == active() }
											return base.Button{TestID: prefix + "-" + item().id, Ref: ref, AutoFocus: focus, Selected: selected, LabelFunc: func() string { return item().title + " · " + item().detail },
												OnPress: func(core.PressEvent) { s.open(item().route) },
												Style:   core.Style{Padding: core.Symmetric(4, 8), MinHeight: core.Pt(rowMinHeight), CornerRadius: 6, Direction: core.Column, JustifyContent: core.JustifyCenter, AlignItems: core.AlignStart},
												StyleFunc: func() core.Style {
													st := hoverLook()
													if selected() {
														st.Background = colors.Surface()
														st.Borders = core.All(1)
														st.BorderColor = colors.Line()
													}
													return st
												},
												Children: []core.Node{
													core.Text{ContentFunc: func() string { return item().title }, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{TextOverflow: core.EllipsizeTail, FontWeight: ui.Medium}), StyleFunc: ui.Colored(colors.Text)},
													core.Text{ContentFunc: func() string { return item().detail }, Style: ui.TypeCaption, StyleFunc: ui.Colored(colors.Warn)},
												}}
										}),
										core.Dynamic(func(*core.Scope) core.Node {
											if msg := model().heldNote; msg != "" {
												return note(msg)
											}
											return nil
										}),
									}}
								},
							},
						},
					}
				},
			},

			// 2. Running: only rendered when > 0.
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
								OnPress:   func(core.PressEvent) { state.toggleGroup("running") },
								Children: []core.Node{
									chevronIcon(func() bool { return prefs().Running }),
									groupDot(func() core.Color { return cx.Palette().Colors["successSolid"] }),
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
											return renderSessionRow(rowCx, item, "running", false)
										},
									)
								},
							},
						},
					}
				},
			},

			// 3. Recent: always present.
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
								OnPress:   func(core.PressEvent) { state.toggleGroup("recent") },
								Children: []core.Node{
									chevronIcon(func() bool { return prefs().Recent }),
									core.Show{
										When: func() bool { return len(model().unreadDone) > 0 },
										Then: func(*core.Scope) core.Node {
											return groupDot(func() core.Color { return cx.Palette().Colors["successSolid"] })
										},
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
										Style:    core.Style{MinHeight: core.Pt(actionSize)},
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
						Then: func(*core.Scope) core.Node {
							children := []core.Node{
								core.Each(
									func() []activityRow { return model().unreadDone },
									func(item activityRow) sessionKey { return item.sessionKey },
									func(rowCx *core.Scope, item func() activityRow, _ func() int) core.Node {
										return renderSessionRow(rowCx, item, "recent", true)
									},
								),
								core.Each(
									func() []recentRow { return model().recent },
									func(item recentRow) sessionKey { return item.sessionKey },
									func(rowCx *core.Scope, visit func() recentRow, _ func() int) core.Node {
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
							return core.View{Style: core.Style{Gap: 2}, Children: children}
						},
					},
				},
			},
		},
	}
}

func (s *workspaceShell) activityContent(cx *core.Scope, active func() nativeRoute, state *liveSessionsState) core.Node {
	colors := ui.ColorsOf(cx)
	model := state.model
	return core.Dynamic(func(overlayCx *core.Scope) core.Node {
		footer := new(core.Ref)
		initial := core.Untracked(overlayCx, model)
		focusFooter := initial.need == 0 && len(initial.status) == 0 && len(initial.recent) == 0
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
						Children: []core.Node{s.liveSessionsList(overlayCx, state, active, nav)},
					},
				},
			},
			base.Button{
				Ref:       footer,
				AutoFocus: focusFooter,
				TestID:    "all-sessions",
				Label:     locales.AllSessions(overlayCx),
				OnPress: func(core.PressEvent) {
					s.open(nativeRoute{kind: routeSessions})
				},
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					MinHeight:      core.Pt(shellSizes(cx).RowMin),
					Padding:        core.Symmetric(4, 12),
					Borders:        core.Edges{Top: 1},
					Cursor:         core.CursorDefault,
				},
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: colors.Line(), Hover: &core.Style{Background: colors.Hover()}, FocusVisible: ui.FocusRing(overlayCx, -2)}
				},
				Children: []core.Node{
					core.Text{Content: locales.AllSessions(overlayCx), Style: ui.TypeBody},
					ui.Icon(lucide.ChevronRight, 16, colors.Muted),
				},
			},
		}}
	})
}

func (s *workspaceShell) sidebarSessionSections(cx *core.Scope, model sessionActivityView) []ui.SidebarSection {
	sections := []ui.SidebarSection{{Title: locales.Sessions(cx), TestID: "sidebar-sessions", Items: []ui.SidebarItem{
		{ID: "/sessions", Text: locales.AllSessions(cx), Icon: lucide.Activity, TestID: "sidebar-all-sessions"},
	}}}
	groups := []struct {
		title, testID string
		rows          []activityRow
	}{
		{locales.SessionNeedsYou(cx), "sidebar-sessions-needs", model.needs},
		{locales.SessionRunning(cx), "sidebar-sessions-running", model.running},
		{"Recent", "sidebar-sessions-recent", model.unreadDone},
	}
	item := func(key sessionKey, path, title, suffix string) ui.SidebarItem {
		detail := s.botName(cx, key.BotID)
		if suffix != "" {
			detail += " · " + suffix
		}
		return ui.SidebarItem{
			ID: path, Text: title, Subtitle: detail,
			TestID: fmt.Sprintf("sidebar-session-%s-%d", key.BotID, key.ID),
		}
	}
	for _, group := range groups {
		section := ui.SidebarSection{Title: group.title, TestID: group.testID}
		for _, row := range group.rows {
			id := row.route().path()
			if row.main {
				id = "session:" + id
			}
			entry := item(row.sessionKey, id, row.title, row.disambiguator)
			if row.state == api.SessionActivityStateFailed {
				entry.Subtitle += " · " + locales.SessionFailed(cx)
			} else if activityUnread(row.state) && row.unread {
				entry.Subtitle += " · Unread"
			}
			section.Items = append(section.Items, entry)
		}
		if group.testID == "sidebar-sessions-recent" {
			for _, row := range model.recent {
				section.Items = append(section.Items, item(row.sessionKey, row.sessionKey.route().path(), row.Title, row.disambiguator))
			}
		}
		if len(section.Items) > 0 {
			sections = append(sections, section)
		}
	}
	return sections
}

func (s *workspaceShell) activityControl(cx *core.Scope, opened func() bool, anchor *core.Ref, state *liveSessionsState) core.Node {
	colors := ui.ColorsOf(cx)
	model := state.model
	idleSize := core.Points(32)
	iconSize := core.Points(16)
	if touchPlatform(cx) {
		iconSize = shellSizes(cx).HeaderIcon
		idleSize = shellSizes(cx).Target
	} else {
		idleSize = 44
	}
	face := core.Dynamic(func(*core.Scope) core.Node {
		pill := model().pill
		if pill.tone == pillToneIdle {
			return core.View{
				Style:    core.Style{Width: core.Pt(idleSize), Height: core.Pt(idleSize), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
				Children: []core.Node{ui.Icon(lucide.Activity, iconSize, colors.Muted)},
			}
		}
		var dotTint, textTint, bgTint func() core.Color
		switch pill.tone {
		case pillToneIdle:
			return nil
		case pillToneNeeds:
			dotTint = colors.Warn
			textTint = colors.Warn
			bgTint = func() core.Color { return ui.Alpha(colors.Warn(), 0.14) }
		case pillToneRunning:
			dotTint = colors.Up
			textTint = colors.Text
			bgTint = func() core.Color { return ui.Alpha(colors.Text(), 0.08) }
		case pillToneUnread:
			dotTint = colors.Up
			textTint = colors.Up
			bgTint = func() core.Color { return ui.Alpha(colors.Up(), 0.14) }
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
		return core.View{
			Style: core.Style{
				Direction: core.Row, AlignItems: core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				Gap:            6,
				Height:         core.Pt(32),
				Padding:        core.Symmetric(0, 8),
				CornerRadius:   999,
			},
			StyleFunc: ui.Filled(bgTint),
			Children:  children,
		}
	})
	label := func() string { return model().label }
	tooltip := ui.Tooltip{Text: "Sessions"}
	look := func() core.Style {
		return core.Style{Hover: &core.Style{Background: colors.Hover()}, FocusVisible: ui.FocusRing(cx, -2)}
	}
	style := core.Style{CornerRadius: shellSizes(cx).RadiusPill, Cursor: core.CursorDefault, FlexShrink: core.NoShrink}
	if touchPlatform(cx) {
		style.MinWidth, style.MinHeight = core.Pt(idleSize), core.Pt(idleSize)
		style.AlignItems, style.JustifyContent = core.AlignCenter, core.JustifyCenter
	}
	return base.Button{TestID: "open-activity", Ref: anchor, LabelFunc: label, Tooltip: tooltip, Children: []core.Node{face}, Style: style, StyleFunc: look, Selected: opened, OnPress: func(core.PressEvent) { s.toggleActivity() }}
}

func activityUnread(state api.SessionActivityState) bool {
	return state == api.SessionActivityStateDone || state == api.SessionActivityStateFailed
}

package main

import (
	"cmp"
	"encoding/json/v2"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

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
	tasks      []activityTarget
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
	botID             string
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
			case row.state == api.SessionActivityStateAttention || row.state == api.SessionActivityStateFailed:
				view.needs = append(view.needs, row)
			case (!row.main || row.activeMonitors > 0) && (row.state == api.SessionActivityStateRunning || row.state == api.SessionActivityStateQueued || row.state == sessionStalledState || row.state == api.SessionActivityStateOffline || row.activeMonitors > 0):
				view.running = append(view.running, row)
			case !row.main && row.state == api.SessionActivityStateDone && eligible[row.sessionKey]:
				view.unreadDone = append(view.unreadDone, row)
			}
		}
		if board.TaskAttention != nil {
			for _, task := range *board.TaskAttention {
				target := activityTarget{id: "task-" + task.Key, title: task.Title, detail: task.Key, botID: task.AssigneeBotId, route: nativeRoute{kind: routeTask, taskKey: task.Key}}
				view.tasks = append(view.tasks, target)
				view.targets = append(view.targets, target)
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
			view.targets = append(view.targets, activityTarget{id: "setup-" + a.Id, title: a.Name, detail: "Configure", botID: a.BotId, route: target})
		}
	}
	if held != nil {
		for _, e := range held.Events {
			view.targets = append(view.targets, activityTarget{id: "held-" + e.Id, title: cmp.Or(e.Content, e.EventType), detail: "Decide on Board", route: nativeRoute{kind: routeBoard}})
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
	// Recent holds only read visits, capped at five rows. Unread results are their own group.
	recentLimit := 5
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

type liveSessionsState struct {
	model func() sessionActivityView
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
	return &liveSessionsState{model: model}
}

// avatarRing and avatarDot derive the BotAvatar status signals for a Session row in a group.
func avatarRing(group string) string {
	switch group {
	case "needs":
		return "needs"
	case "running":
		return "running"
	}
	return ""
}

func avatarDot(row activityRow, group string) string {
	if row.state == api.SessionActivityStateFailed {
		return "failed"
	}
	if group == "unread" {
		return "unread"
	}
	return ""
}

func (s *workspaceShell) sidebarSessionSections(cx *core.Scope, model sessionActivityView) []ui.SidebarSection {
	groups := []struct {
		title, testID, group string
		rows                 []activityRow
	}{
		{locales.SessionNeedsYou(cx), "sidebar-sessions-needs", "needs", model.needs},
		{locales.SessionRunning(cx), "sidebar-sessions-running", "running", model.running},
		{"Unread", "sidebar-sessions-unread", "unread", model.unreadDone},
	}
	item := func(row activityRow, group string) ui.SidebarItem {
		id := row.route().path()
		if row.main {
			id = "session:" + id
		}
		return ui.SidebarItem{
			ID: id, Text: row.title,
			Leading:      botAvatarStatus(cx, row.BotID, s.botName(cx, row.BotID), 20, avatarRing(group), avatarDot(row, group), false),
			LeadingWidth: 28,
			TestID:       fmt.Sprintf("sidebar-session-%s-%d", row.BotID, row.ID),
		}
	}
	var sections []ui.SidebarSection

	for _, group := range groups {
		section := ui.SidebarSection{Title: group.title, TestID: group.testID}
		for _, row := range group.rows {
			section.Items = append(section.Items, item(row, group.group))
		}
		if group.group == "needs" {
			for _, task := range model.tasks {
				section.Items = append(section.Items, ui.SidebarItem{
					ID: task.route.path(), Text: task.title,
					Leading:      botAvatarStatus(cx, task.botID, s.botName(cx, task.botID), 20, "needs", "", false),
					LeadingWidth: 28,
					TestID:       "sidebar-task-" + task.detail,
				})
			}
		}
		if len(section.Items) > 0 {
			sections = append(sections, section)
		}
	}
	if len(model.recent) > 0 {
		section := ui.SidebarSection{Title: "Recent", TestID: "sidebar-sessions-recent"}
		for _, visit := range model.recent {
			section.Items = append(section.Items, ui.SidebarItem{
				ID: visit.sessionKey.route().path(), Text: visit.Title,
				Leading:      botAvatarStatus(cx, visit.BotID, s.botName(cx, visit.BotID), 20, "", "", true),
				LeadingWidth: 28,
				TestID:       fmt.Sprintf("sidebar-session-%s-%d", visit.BotID, visit.ID),
			})
		}
		sections = append(sections, section)
	}
	// All sessions stays last, below every group.
	sections = append(sections, ui.SidebarSection{Title: locales.Sessions(cx), TestID: "sidebar-sessions", Items: []ui.SidebarItem{
		{ID: "/sessions", Text: locales.AllSessions(cx), Icon: lucide.Activity, TestID: "sidebar-all-sessions"},
	}})
	return sections
}

func activityUnread(state api.SessionActivityState) bool {
	return state == api.SessionActivityStateDone || state == api.SessionActivityStateFailed
}

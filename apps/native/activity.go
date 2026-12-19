package main

import (
	"cmp"
	"encoding/json/v2"
	"errors"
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

// readableSessionTitle mirrors the web session-title guard and the server
// title derivation: machine envelopes (whole JSON values, tool-input
// payloads such as `bash {"command":"…"}`) are not readable titles, while
// bracketed prose such as "[iOS] fix the settings page" is. Display paths
// fall back when it returns "".
func readableSessionTitle(title string) string {
	text := strings.Join(strings.Fields(title), " ")
	if isPayloadTitle(text) {
		return ""
	}
	return text
}

func isPayloadTitle(text string) bool {
	switch {
	case text == "":
		return true
	case strings.HasPrefix(text, "Dex Task: {"):
		return true
	case strings.HasPrefix(text, "<tool") || strings.HasPrefix(text, "<function") || strings.HasPrefix(text, "<invoke"):
		return true
	case strings.HasPrefix(text, "```"):
		return true
	}
	return isJSONEnvelope(text)
}

func isJSONEnvelope(text string) bool {
	if isJSONValue(text) {
		return true
	}
	head, rest, ok := strings.Cut(text, " ")
	return ok && isToolName(head) && isJSONValue(rest)
}

func isJSONValue(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || (text[0] != '{' && text[0] != '[') {
		return false
	}
	var value any
	return json.Unmarshal([]byte(text), &value) == nil
}

func isToolName(text string) bool {
	for i, r := range text {
		switch {
		case r == '_' || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z'):
		case i > 0 && (('0' <= r && r <= '9') || r == '.' || r == '-'):
		default:
			return false
		}
	}
	return text != ""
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
			title := cmp.Or(readableSessionTitle(row.Title), "Session #"+strconv.FormatInt(row.Id, 10))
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
		row.Title = cmp.Or(readableSessionTitle(titles[row.sessionKey]), readableSessionTitle(row.Title), "New session")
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
	for _, rows := range [][]activityRow{view.needs, view.running, view.unreadDone} {
		for _, row := range rows {
			countTitle(row.BotID, row.title)
		}
	}
	for _, row := range view.recent {
		countTitle(row.BotID, row.Title)
	}
	markDisambiguated := func(row *activityRow) {
		if titleCounts[row.BotID][row.title] > 1 {
			row.disambiguator = "#" + strconv.FormatInt(row.ID, 10)
		}
	}
	for i := range view.needs {
		markDisambiguated(&view.needs[i])
	}
	for i := range view.running {
		markDisambiguated(&view.running[i])
	}
	for i := range view.unreadDone {
		markDisambiguated(&view.unreadDone[i])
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

func (s *workspaceShell) markSessionsSeen(cx *core.Scope, keys []sessionKey) {
	if len(keys) == 0 {
		return
	}
	ctx := s.ctx
	go func() {
		var failure error
		marked := false
		for _, key := range keys {
			if err := s.client.MarkSessionSeen(ctx, key.BotID, key.ID); err != nil {
				failure = err
				break
			}
			marked = true
		}
		postCurrent(ctx, cx, func() {
			if errors.Is(failure, errDexAuthRequired) {
				s.authExpired()
				return
			}
			if marked {
				s.store.refreshAttention()
			}
			if failure != nil {
				cx.ShowAlert(core.AlertConfig{Title: locales.MarkSessionRead(cx), Message: viewError(failure),
					Actions: []core.AlertAction{{Label: locales.NavCancel(cx)}}}, nil)
			}
		})
	}()
}

func (s *workspaceShell) sidebarSessionSections(cx *core.Scope, model sessionActivityView, live func() sessionActivityView) []ui.SidebarSection {
	// Bots and Sessions are parallel first-level groups. Sessions is one parent section;
	// Needs you / Running / Unread / Recent are indented subgroups inside it, and All
	// sessions is the parent group's bottom entry — never sibling sections.
	//
	// Row content is read through live() (not the snapshot above): NSGo keeps a row's
	// Content node mounted by key while the model changes underneath it, so static
	// titles, counts, and avatar rings would go stale when a Session changes group.
	colors := ui.ColorsOf(cx)

	findLive := func(key sessionKey) (activityRow, string, bool) {
		m := live()
		for _, row := range m.needs {
			if row.sessionKey == key {
				return row, "needs", true
			}
		}
		for _, row := range m.running {
			if row.sessionKey == key {
				return row, "running", true
			}
		}
		for _, row := range m.unreadDone {
			if row.sessionKey == key {
				return row, "unread", true
			}
		}
		for _, visit := range m.recent {
			if visit.sessionKey == key {
				return activityRow{sessionKey: key, title: visit.Title, disambiguator: visit.disambiguator}, "recent", true
			}
		}
		return activityRow{}, "", false
	}

	subtitleFor := func(title, botID, disambiguator string) string {
		m := live()
		count := 0
		for _, rows := range [][]activityRow{m.needs, m.running, m.unreadDone} {
			for _, row := range rows {
				if row.title == title {
					count++
				}
			}
		}
		for _, visit := range m.recent {
			if visit.Title == title {
				count++
			}
		}
		if count <= 1 {
			return ""
		}
		parts := []string{s.botName(cx, botID)}
		if disambiguator != "" {
			parts = append(parts, disambiguator)
		}
		return strings.Join(parts, " · ")
	}

	markAllButtonSize := func() core.Points {
		if touchPlatform(cx) {
			return 44
		}
		return 24
	}
	headingItem := func(title, group, testID string) ui.SidebarItem {
		label := func() string {
			m := live()
			count := 0
			switch group {
			case "needs":
				count = len(m.needs)
			case "running":
				count = len(m.running)
			case "unread":
				count = len(m.unreadDone)
			case "recent":
				count = len(m.recent)
			}
			return fmt.Sprintf("%s (%d)", title, count)
		}
		children := []core.Node{
			core.Text{ContentFunc: label, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{FontWeight: ui.Medium, FlexShrink: core.Shrink(1), TextOverflow: core.EllipsizeTail}), StyleFunc: ui.Colored(colors.Muted)},
		}
		if group == "unread" {
			children = append(children,
				core.View{Style: core.Style{FlexGrow: 1}},
				ui.IconButton{
					TestID: "sidebar-mark-all-read", Icon: lucide.CheckCheck, Label: locales.MarkAllSessionsRead(cx),
					// The glyph stays 12pt; on touch platforms the button box grows to a
					// 44pt target (Size is the hit box; the framework does not enlarge it).
					Size:     markAllButtonSize(),
					IconSize: 12,
					OnPress: func() {
						keys := make([]sessionKey, 0)
						for _, row := range live().unreadDone {
							keys = append(keys, row.sessionKey)
						}
						s.markSessionsSeen(cx, keys)
					},
				},
			)
		}
		return ui.SidebarItem{
			ID: "session-group:" + testID, Text: label(), TextFunc: label, TestID: testID,
			Content: core.View{
				Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, FlexGrow: 1, MinWidth: core.Pt(0), Padding: core.Edges{Top: 4, Bottom: 1}},
				Children: children,
			},
		}
	}

	rowContent := func(key sessionKey, fallbackTitle string) core.Node {
		titleFunc := func() string {
			if row, _, ok := findLive(key); ok {
				return row.title
			}
			return fallbackTitle
		}
		subtitleFunc := func() string {
			if row, _, ok := findLive(key); ok {
				return subtitleFor(row.title, row.BotID, row.disambiguator)
			}
			return ""
		}
		texts := []core.Node{
			core.Text{ContentFunc: titleFunc, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail})},
			core.Show{When: func() bool { return subtitleFunc() != "" }, Then: func(*core.Scope) core.Node {
				return core.Text{ContentFunc: subtitleFunc, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail}), StyleFunc: ui.Colored(colors.Muted)}
			}},
		}
		sizes := shellSizes(cx)
		rowGap := core.Points(10)
		rowMin := core.Points(36)
		if touchPlatform(cx) {
			rowGap = 12
			rowMin = sizes.RowMin
		}
		avatar := core.Dynamic(func(*core.Scope) core.Node {
			row, group, ok := findLive(key)
			if !ok {
				return sessionStatusGlyph(cx, sizes.Avatar, "", "", false)
			}
			return sessionStatusGlyph(cx, sizes.Avatar, avatarRing(group), avatarDot(row, group), group == "recent")
		})
		return core.View{
			Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: rowGap, FlexGrow: 1, MinWidth: core.Pt(0), MinHeight: core.Pt(rowMin)},
			Children: []core.Node{avatar, core.View{Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Gap: 1}, Children: texts}},
		}
	}

	item := func(row activityRow, group string) ui.SidebarItem {
		id := row.route().path()
		if row.main {
			id = "session:" + id
		}
		item := ui.SidebarItem{
			ID: id, Text: row.title,
			Content: rowContent(row.sessionKey, row.title),
			TestID:  fmt.Sprintf("sidebar-session-%s-%d", row.BotID, row.ID),
		}
		if group == "unread" {
			key := row.sessionKey
			item.Menu = []core.Node{ui.MenuItem{
				Text: locales.MarkSessionRead(cx), TestID: fmt.Sprintf("sidebar-session-%s-%d-mark-read", key.BotID, key.ID),
				OnSelect: func() { s.markSessionsSeen(cx, []sessionKey{key}) },
			}}
		}
		return item
	}

	section := ui.SidebarSection{Title: locales.Sessions(cx), TestID: "sidebar-sessions"}

	if len(model.needs) > 0 {
		section.Items = append(section.Items, headingItem(locales.SessionNeedsYou(cx), "needs", "sidebar-sessions-needs"))
		for _, row := range model.needs {
			section.Items = append(section.Items, item(row, "needs"))
		}
	}
	if len(model.running) > 0 {
		section.Items = append(section.Items, headingItem(locales.SessionRunning(cx), "running", "sidebar-sessions-running"))
		for _, row := range model.running {
			section.Items = append(section.Items, item(row, "running"))
		}
	}
	if len(model.unreadDone) > 0 {
		section.Items = append(section.Items, headingItem(locales.SessionUnread(cx), "unread", "sidebar-sessions-unread"))
		for _, row := range model.unreadDone {
			section.Items = append(section.Items, item(row, "unread"))
		}
	}
	if len(model.recent) > 0 {
		section.Items = append(section.Items, headingItem(locales.SessionRecent(cx), "recent", "sidebar-sessions-recent"))
		for _, visit := range model.recent {
			section.Items = append(section.Items, ui.SidebarItem{
				ID: visit.sessionKey.route().path(), Text: visit.Title,
				Content: rowContent(visit.sessionKey, visit.Title),
				TestID:  fmt.Sprintf("sidebar-session-%s-%d", visit.BotID, visit.ID),
			})
		}
	}
	// All sessions is the Sessions group's own bottom entry, below every subgroup. Same first
	// column and row geometry as the Bot and Session rows above it.
	allSizes := shellSizes(cx)
	allGap := core.Points(10)
	allMin := core.Points(36)
	iconSize := core.Points(16)
	if touchPlatform(cx) {
		allGap = 12
		allMin = allSizes.RowMin
		iconSize = 20
	}
	section.Items = append(section.Items, ui.SidebarItem{
		ID: "/sessions", Text: locales.AllSessions(cx), TestID: "sidebar-all-sessions",
		Content: core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: allGap, FlexGrow: 1, MinWidth: core.Pt(0), MinHeight: core.Pt(allMin)},
			Children: []core.Node{
				core.View{Style: core.Style{Width: core.Pt(allSizes.Avatar), AlignItems: core.AlignCenter, FlexShrink: core.NoShrink}, Children: []core.Node{ui.Icon(lucide.Activity, iconSize, colors.Muted)}},
				core.Text{Content: locales.AllSessions(cx), MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexShrink: core.Shrink(1), TextOverflow: core.EllipsizeTail})},
			},
		},
	})
	return []ui.SidebarSection{section}
}
func activityUnread(state api.SessionActivityState) bool {
	return state == api.SessionActivityStateDone || state == api.SessionActivityStateFailed
}

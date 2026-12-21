package main

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/engine"
)

func (s *workspaceShell) reloadPane() {
	s.navigation.Set(nil)
	s.reload.Set(s.reload.GetUntracked() + 1)
}

const refreshNavigation = "refreshNavigation"

var sessionKinds = []string{"Main", "Session", "Automation", "Channel"}

func (s *workspaceShell) refreshNavigation() {
	if s.host.ready && s.host.send != nil {
		s.host.send("dex-native-action", nativeAction{Action: refreshNavigation})
	}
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
	if row.Kind == "Main" {
		return nativeAction{Action: "openSession", BotID: row.BotID}
	}
	return nativeAction{Action: "openSession", BotID: row.BotID, SessionID: row.ID}
}

func (m navigationModel) session(botID string, id int64) *navigationSession {
	for _, group := range m.SessionGroups {
		for i, row := range group.Sessions {
			if row.ID == id && row.BotID == botID {
				return &group.Sessions[i]
			}
		}
	}
	return nil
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
			for _, group := range s.model().SessionGroups {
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

func (row navigationSession) canMarkRead() bool {
	return row.ID > 0 && notificationSegment(row.BotID) && slices.Contains(row.Actions, "markRead")
}

func (s *workspaceShell) markSessionsSeen(cx *core.Scope, keys []navigationSession) {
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
				s.refreshNavigation()
			}
			if failure != nil {
				cx.ShowAlert(core.AlertConfig{Title: locales.MarkSessionRead(cx), Message: viewError(failure),
					Actions: []core.AlertAction{{Label: locales.NavCancel(cx)}}}, nil)
			}
		})
	}()
}

func (s *workspaceShell) markAllRead(cx *core.Scope, rows []navigationSession) core.Node {
	var unread []navigationSession
	for _, row := range rows {
		if row.canMarkRead() {
			unread = append(unread, row)
		}
	}
	if len(unread) == 0 {
		return nil
	}
	return ui.IconButton{TestID: "sidebar-mark-all-read", Icon: lucide.CheckCheck, Label: locales.MarkAllSessionsRead(cx), Size: shellSizes(cx).Target, IconSize: 14, OnPress: func() { s.markSessionsSeen(cx, unread) }}
}

func (s *workspaceShell) filteredSessionSections(cx *core.Scope, sheet bool, keep func(navigationSession, navigationGroup) bool) []ui.SidebarSection {
	var sections []ui.SidebarSection
	for _, group := range s.model().SessionGroups {
		section := ui.SidebarSection{TestID: "sessions-" + group.ID, Title: group.Label, Collapsible: true, DefaultClosed: group.CollapsedByDefault && !sheet, Actions: s.markAllRead(cx, group.Sessions)}
		for _, row := range group.Sessions {
			if row.Kind == "Main" && (group.ID == "other" || sheet && row.BotID == s.activeRoute().botID) {
				continue
			}
			if keep != nil && !keep(row, group) {
				continue
			}
			item := s.sessionRow(cx, row)
			if row.canMarkRead() {
				// Split sidebars keep a keyed row across groups, including its initial menu.
				item.ID = "unread:" + item.ID
				item.Menu = []core.Node{ui.MenuItem{Text: locales.MarkSessionRead(cx), TestID: item.TestID + "-mark-read", OnSelect: func() { s.markSessionsSeen(cx, []navigationSession{row}) }}}
			}
			section.Items = append(section.Items, item)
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
			for _, bot := range s.model().Bots {
				items = append(items, item(bot.ID, bot.Name))
			}
			return items
		}),
	}}
	kind := core.NewSignal(cx, "All kinds")
	kindFilter := ui.Menu{TestID: "sessions-kind-filter", LabelFunc: kind.Get, Trigger: ui.Button{TextFunc: kind.Get, Icon: lucide.ChevronDown, Variant: ui.ButtonGhost}}
	for _, name := range append([]string{"All kinds"}, sessionKinds...) {
		kindFilter.Children = append(kindFilter.Children, ui.MenuItem{Text: name, Checked: func() bool { return kind.Get() == name }, OnSelect: func() { kind.Set(name) }})
	}
	filtered := func() []navigationSession {
		var rows []navigationSession
		bot, needle := active().botID, strings.ToLower(strings.TrimSpace(query.Get()))
		for _, group := range s.model().SessionGroups {
			for _, row := range group.Sessions {
				if bot != "" && row.BotID != bot && !slices.Contains(row.SourceBotIDs, bot) || kind.Get() != "All kinds" && row.Kind != kind.Get() {
					continue
				}
				if strings.Contains(strings.ToLower(row.Title), needle) || strings.Contains(strings.ToLower(s.botName(cx, row.BotID)), needle) {
					rows = append(rows, row)
				}
			}
		}
		return rows
	}
	action := newViewAction(cx, s)
	pending := make(map[string]string)
	forkEntries := make(map[string]int64)
	run := func(op string, session navigationSession) {
		targetBot := session.BotID
		path := sessionPath(targetBot, session.ID)
		key := path + "/" + op
		requestID := pending[key]
		if requestID == "" {
			requestID = uuid.NewV7().String()
			pending[key] = requestID
		}
		var fork api.ForkSession201JSONResponse
		entry := forkEntries[key]
		noHistory := locales.NoForkHistory(cx)
		action.run(func(ctx context.Context) error {
			switch op {
			case "clear":
				return s.client.doJSON(ctx, http.MethodPost, path+"/clear", api.ClearContextJSONRequestBody{Id: requestID}, nil)
			case "compact":
				return s.client.doJSON(ctx, http.MethodPost, path+"/compact", api.CompactSessionJSONRequestBody{Id: &requestID}, nil)
			case "fork":
				if entry == 0 {
					var err error
					entry, err = s.latestForkEntry(ctx, path)
					if err != nil {
						return err
					}
					if entry == 0 {
						return errors.New(noHistory)
					}
				}
				return s.client.doJSON(ctx, http.MethodPost, path+"/fork", api.ForkSessionJSONRequestBody{EntryId: entry, Id: &requestID}, &fork)
			}
			return nil
		}, func(err error) {
			if err != nil && entry > 0 {
				forkEntries[key] = entry
			}
			if err == nil {
				delete(pending, key)
				delete(forkEntries, key)
				s.refreshNavigation()
				if fork.SessionId > 0 {
					s.action(nativeAction{Action: "openSession", BotID: targetBot, SessionID: fork.SessionId})
				}
			}
		})
	}

	labels := map[string]string{"fork": locales.ForkSession(cx), "compact": locales.CompactSession(cx), "clear": locales.ClearMain(cx), "markRead": locales.MarkSessionRead(cx)}
	sessionItem := func(row *core.Scope, c navigationSession) core.Node {
		menu := core.Dynamic(func(*core.Scope) core.Node {
			if len(c.Actions) == 0 || !notificationSegment(c.BotID) || c.ID <= 0 {
				return nil
			}
			m := ui.Menu{TestID: "session-actions-" + strconv.FormatInt(c.ID, 10), Trigger: ui.Button{Icon: lucide.Ellipsis, Label: locales.SessionActions(row), Variant: ui.ButtonGhost}}
			for _, op := range c.Actions {
				if labels[op] == "" || op == "clear" && c.Kind != "Main" {
					continue
				}
				m.Children = append(m.Children, ui.MenuItem{Text: labels[op], Disabled: action.busy.Get, OnSelect: func() {
					switch op {
					case "clear":
						row.ShowAlert(core.AlertConfig{Title: locales.ClearMain(row), Message: locales.ClearMainConfirm(row), Cancelable: true, Actions: []core.AlertAction{{Label: locales.NavCancel(row)}, {Label: locales.ClearMain(row)}}}, func(i int) {
							if i == 1 {
								run(op, c)
							}
						})
					case "markRead":
						s.markSessionsSeen(cx, []navigationSession{c})
					default:
						run(op, c)
					}
				}})
			}
			return m
		})
		title := c.Title
		leading := c.glyph(row)
		if c.Kind == "Main" {
			title = locales.MainChat(row)
			leading = s.botAvatarNode(c.BotID, 28)
		}
		_, _, status := sessionStatus(row, api.SessionActivityState(c.State))
		detail := s.botName(row, c.BotID) + " · " + c.Kind + " · " + status
		return ui.FormRow{
			LeadingWidth: shellSizes(row).Avatar,
			Leading:      leading,
			Title:        title,
			Detail:       detail,
			OnPress:      func() { s.action(c.action()) },
			Control:      menu,
		}
	}
	sizes := shellSizes(cx)
	colors := ui.ColorsOf(cx)
	grouped := core.Dynamic(func(inner *core.Scope) core.Node {
		var mainRows, needsRows, runningRows, unreadRows, recentRows []navigationSession
		for _, c := range filtered() {
			switch {
			case c.Kind == "Main":
				mainRows = append(mainRows, c)
			case c.State == "attention" || c.State == "failed" || c.State == "stalled":
				needsRows = append(needsRows, c)
			case c.State == "running":
				runningRows = append(runningRows, c)
			case c.Unread:
				unreadRows = append(unreadRows, c)
			default:
				recentRows = append(recentRows, c)
			}
		}
		type groupDef struct {
			id      string
			title   string
			rows    []navigationSession
			actions core.Node
		}
		groups := []groupDef{
			{id: "main", title: "", rows: mainRows},
			{id: "needs", title: "NEEDS YOU", rows: needsRows},
			{id: "running", title: "RUNNING", rows: runningRows},
			{id: "unread", title: "UNREAD", rows: unreadRows, actions: s.markAllRead(inner, unreadRows)},
			{id: "recent", title: "RECENT", rows: recentRows},
		}
		var nodes []core.Node
		for _, g := range groups {
			if len(g.rows) == 0 {
				continue
			}
			var children []core.Node
			for _, c := range g.rows {
				children = append(children, sessionItem(inner, c))
			}
			if g.title != "" {
				var right core.Node = core.Text{Content: strconv.Itoa(len(g.rows)), Style: core.Style{FontSize: sizes.Section, FontWeight: sizes.WeightName}, StyleFunc: ui.Colored(colors.Muted)}
				leftText := g.title + "  " + strconv.Itoa(len(g.rows))
				if g.id == "unread" && len(g.rows) > 0 {
					rowsToMark := slices.Clone(g.rows)
					right = base.Button{
						TestID:  "sidebar-mark-all-read",
						Label:   locales.MarkAllSessionsRead(inner),
						OnPress: func(core.PressEvent) { s.markSessionsSeen(cx, rowsToMark) },
						Style:   core.Style{MinHeight: core.Pt(24), Padding: core.Symmetric(0, 4), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Cursor: core.CursorDefault},
						Children: []core.Node{
							core.Text{Content: "Mark all read", Style: core.Style{FontSize: sizes.Detail, FontWeight: sizes.WeightName}, StyleFunc: ui.Colored(colors.Muted)},
						},
					}
				} else {
					leftText = g.title
				}
				header := core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Padding: core.Edges{Left: 4, Right: 4, Bottom: 4}},
					Children: []core.Node{
						core.Text{Content: leftText, Style: core.Style{FontSize: sizes.Section, FontWeight: sizes.WeightName}, StyleFunc: ui.Colored(colors.Muted)},
						right,
					},
				}
				nodes = append(nodes, core.View{Style: core.Style{Gap: 4}, Children: []core.Node{header, ui.FormSection{Children: children}}})
			} else {
				nodes = append(nodes, ui.FormSection{Children: children})
			}
		}
		return core.View{Style: core.Style{Gap: 16}, Children: nodes}
	})
	return viewScroll("sessions-view", ui.Input{TestID: "sessions-search", Label: "Search sessions", Placeholder: "Search title or Bot name", Value: query.Get, OnChange: query.Set},
		core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6}, Children: []core.Node{filter, kindFilter}},
		action.feedback(), grouped)
}

func (s *workspaceShell) latestForkEntry(ctx context.Context, path string) (int64, error) {
	readCtx, cancel := context.WithTimeout(ctx, workspaceRequestTimeout)
	defer cancel()
	var snapshot *transcriptEvent
	err := s.client.readTranscript(readCtx, path, func(e transcriptEvent) {
		if e.Type == "snapshot" {
			snapshot = &e
			cancel()
		}
	})
	if snapshot == nil {
		return 0, err
	}
	if id := finishedAssistantEntry(snapshot.Items); id > 0 {
		return id, nil
	}
	for before := snapshot.HistoryBefore; before > 0; {
		var page engine.History
		err := s.client.doJSON(ctx, http.MethodGet, path+"/history?before="+strconv.FormatInt(before, 10), nil, &page)
		if err != nil {
			return 0, err
		}
		if id := finishedAssistantEntry(page.Items); id > 0 {
			return id, nil
		}
		if page.NextBefore >= before {
			break
		}
		before = page.NextBefore
	}
	return 0, nil
}

func finishedAssistantEntry(items []engine.Item) int64 {
	// A single committed assistant entry can contain both text and tool
	// calls. Forking there would copy a call without its result.
	tools := make(map[int64]bool)
	for _, item := range items {
		if item.Kind == "tool" {
			tools[item.EntryID] = true
		}
	}
	var entry int64
	for _, item := range items {
		if item.Kind == "assistant" && !tools[item.EntryID] {
			entry = max(entry, item.EntryID)
		}
	}
	return entry
}

func (s *workspaceShell) sessionsSheet(cx *core.Scope) core.Node {
	if s.sessionsQuery == nil {
		s.sessionsQuery = core.NewSignal(cx, "")
	}
	if s.sessionsFilter == nil {
		s.sessionsFilter = core.NewSignal(cx, "all")
	}
	query, filter := s.sessionsQuery, s.sessionsFilter
	sizes := shellSizes(cx)
	colors := ui.ColorsOf(cx)
	chip := func(id, label string) core.Node {
		selected := func() bool { return filter.Get() == id }
		return base.Button{
			TestID:   "sessions-filter-" + id,
			Label:    label,
			Selected: selected,
			OnPress:  func(core.PressEvent) { filter.Set(id) },
			Style: core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				MinHeight:      core.Pt(sizes.Target),
				Padding:        core.Symmetric(0, 12),
				CornerRadius:   sizes.RadiusPill,
				FlexShrink:     core.NoShrink,
				Cursor:         core.CursorDefault,
			},
			StyleFunc: func() core.Style {
				st := core.Style{Hover: &core.Style{Background: ui.Alpha(colors.Text(), 0.06)}, FocusVisible: ui.FocusRing(cx, -2)}
				if selected() {
					st.Selected = &core.Style{Background: ui.Alpha(colors.Text(), 0.1)}
				}
				return st
			},
			Children: []core.Node{core.Text{Content: label, MaxLines: 1, Style: core.Style{FontSize: sizes.Detail, FontWeight: sizes.WeightName}, StyleFunc: func() core.Style {
				color := colors.Muted
				if selected() {
					color = colors.Text
				}
				return core.Style{Color: color()}
			}}},
		}
	}
	sheetRow := func(rowCx *core.Scope, testID, label string, leading core.Node, title, subtitle string, first bool, onPress func()) core.Node {
		return base.Button{
			TestID:  testID,
			Label:   label,
			OnPress: func(core.PressEvent) { onPress() },
			Style: core.Style{
				Direction:  core.Row,
				AlignItems: core.AlignCenter,
				Gap:        12,
				Padding:    core.Symmetric(12, 16),
				MinHeight:  core.Pt(sizes.RowMin),
			},
			StyleFunc: func() core.Style {
				st := core.Style{Pressed: &core.Style{Background: rowCx.Palette().SurfacePressed}}
				if !first {
					st.Borders = core.Edges{Top: 1}
					st.BorderColor = colors.Text().Faded(sizes.SeparatorAlpha)
				}
				return st
			},
			Children: []core.Node{
				core.View{Style: core.Style{Width: core.Pt(sizes.Avatar), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, FlexShrink: core.NoShrink}, Children: []core.Node{leading}},
				core.View{Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(0), Gap: 2}), Children: []core.Node{
					core.Text{Content: title, MaxLines: 1, Style: core.Style{FontSize: sizes.Body, FontWeight: sizes.WeightName, TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(colors.Text)},
					core.Text{Content: subtitle, MaxLines: 1, Style: core.Style{FontSize: sizes.Detail, TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(colors.Muted)},
				}},
				ui.Icon(lucide.ChevronRight, 16, colors.Muted),
			},
		}
	}
	sheetCard := func(cardCx *core.Scope, children []core.Node) core.Node {
		return core.View{
			Style: core.Style{CornerRadius: sizes.RadiusGroup, BorderWidth: 1, Overflow: core.Hidden},
			StyleFunc: func() core.Style {
				return core.Style{Background: cardCx.Palette().Surface, BorderColor: cardCx.Palette().Border}
			},
			Children: children,
		}
	}
	return nativeDialog{
		TestID: "sessions-sheet", Open: s.sessionsOpen.Get, OnOpenChange: func(open bool, _ base.Reason) { s.sessionsOpen.Set(open) }, Label: locales.Sessions(cx),
		NoGrabber: true,
		Style:     core.Style{Height: core.Pct(80)},
		StyleFunc: func() core.Style { return core.Style{Background: colors.Inset()} },
		Children: []core.Node{
			core.View{TestID: "sessions-sheet-grabber", Style: core.Style{Width: core.Pt(36), Height: core.Pt(4), CornerRadius: 2, AlignSelf: core.AlignCenter}, StyleFunc: func() core.Style {
				return core.Style{Background: ui.Alpha(ui.ColorsOf(cx).Text(), 0.2)}
			}},
			core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 8}, Children: []core.Node{
				core.Dynamic(func(*core.Scope) core.Node {
					id := s.activeRoute().botID
					title := locales.Sessions(cx)
					if id != "" {
						title = s.botName(cx, id) + " sessions"
					}
					return core.Text{TestID: "sessions-sheet-title", Content: title, Role: core.RoleHeader, MaxLines: 1, Style: core.Style{FontSize: sizes.Title, FontWeight: sizes.WeightName}, StyleFunc: ui.Colored(colors.Text)}
				}),
				core.Dynamic(func(*core.Scope) core.Node {
					id := s.activeRoute().botID
					if id == "" {
						return nil
					}
					return ui.Button{TestID: "new-isolated-session", Icon: lucide.Plus, Text: "New session", Variant: ui.ButtonPrimary, Style: core.Style{MinHeight: core.Pt(sizes.Target), CornerRadius: sizes.RadiusPill}, OnPress: func() {
						s.action(nativeAction{Action: "newSession", BotID: id})
					}}
				}),
			}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				r := s.activeRoute()
				if !androidPlatform(cx) || !phoneNav(cx) || r.kind != routeChat || r.sessionID == 0 {
					return nil
				}
				return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter}, Children: []core.Node{s.chatMetaBadge(r), s.chatTaskBadge()}}
			}),
			ui.Input{TestID: "sheet-search", Label: "Search sessions", Placeholder: "Search sessions", Value: query.Get, OnChange: query.Set, Style: core.Style{MinHeight: core.Pt(sizes.Target), CornerRadius: sizes.RadiusField}},
			core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8}, Children: []core.Node{
				chip("all", locales.AllSessions(cx)),
				chip("needs", locales.SessionNeedsYou(cx)),
				chip("running", locales.SessionRunning(cx)),
			}},
			core.Scroll{
				TestID: "sheet-sessions",
				Style:  ui.FillRest,
				Children: []core.Node{
					core.Dynamic(func(listCx *core.Scope) core.Node {
						activeBot := s.activeRoute().botID
						q := strings.ToLower(strings.TrimSpace(query.Get()))
						f := filter.Get()
						var needsRows, runningRows, unreadRows, recentRows []navigationSession
						for _, group := range s.model().SessionGroups {
							for _, row := range group.Sessions {
								if row.Kind == "Main" && (group.ID == "other" || row.BotID == activeBot) {
									continue
								}
								switch f {
								case "needs":
									if row.State != "attention" && row.State != "failed" && row.State != "stalled" {
										continue
									}
								case "running":
									if row.State != "running" {
										continue
									}
								}
								if q != "" {
									hay := strings.ToLower(row.Title + " " + s.botName(listCx, row.BotID) + " " + group.Label)
									if !strings.Contains(hay, q) {
										continue
									}
								}
								switch {
								case row.State == "attention" || row.State == "failed" || row.State == "stalled":
									needsRows = append(needsRows, row)
								case row.State == "running":
									runningRows = append(runningRows, row)
								case row.Unread:
									unreadRows = append(unreadRows, row)
								default:
									recentRows = append(recentRows, row)
								}
							}
						}
						var sections []core.Node
						mainLabel := locales.MainChat(listCx)
						if activeBot != "" && f == "all" && (q == "" || strings.Contains(strings.ToLower(s.botName(listCx, activeBot)+" "+mainLabel), q)) {
							mainKey := nativeAction{Action: "openSession", BotID: activeBot}.key()
							sections = append(sections, sheetCard(listCx, []core.Node{
								sheetRow(listCx, "sheet-main-"+activeBot, mainLabel, s.botAvatarNode(activeBot, 28), mainLabel, s.botName(listCx, activeBot), true, func() { s.selectAction(mainKey) }),
							}))
						}
						type sheetGroup struct {
							id    string
							title string
							rows  []navigationSession
						}
						for _, g := range []sheetGroup{
							{"needs", "NEEDS YOU", needsRows},
							{"running", "RUNNING", runningRows},
							{"unread", "UNREAD", unreadRows},
							{"recent", "RECENT", recentRows},
						} {
							if len(g.rows) == 0 {
								continue
							}
							var right core.Node = core.Text{Content: strconv.Itoa(len(g.rows)), Style: core.Style{FontSize: sizes.Section, FontWeight: sizes.WeightName}, StyleFunc: ui.Colored(colors.Muted)}
							leftText := g.title
							if g.id == "unread" {
								var unread []navigationSession
								for _, row := range g.rows {
									if row.canMarkRead() {
										unread = append(unread, row)
									}
								}
								if len(unread) > 0 {
									leftText = g.title + "  " + strconv.Itoa(len(g.rows))
									right = base.Button{
										TestID:  "sidebar-mark-all-read",
										Label:   locales.MarkAllSessionsRead(listCx),
										OnPress: func(core.PressEvent) { s.markSessionsSeen(cx, unread) },
										Style:   core.Style{MinHeight: core.Pt(24), Padding: core.Symmetric(0, 4), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Cursor: core.CursorDefault},
										Children: []core.Node{
											core.Text{Content: "Mark all read", Style: core.Style{FontSize: sizes.Detail, FontWeight: sizes.WeightName}, StyleFunc: ui.Colored(colors.Muted)},
										},
									}
								}
							}
							header := core.View{
								Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Padding: core.Edges{Left: 4, Right: 4, Bottom: 4}},
								Children: []core.Node{
									core.Text{Content: leftText, Style: core.Style{FontSize: sizes.Section, FontWeight: sizes.WeightName}, StyleFunc: ui.Colored(colors.Muted)},
									right,
								},
							}
							var rowNodes []core.Node
							for i, row := range g.rows {
								r := row
								_, _, stateLabel := sessionStatus(listCx, api.SessionActivityState(r.State))
								if r.Unread {
									stateLabel += " · " + locales.SessionUnread(listCx)
								}
								rowNodes = append(rowNodes, sheetRow(
									listCx,
									"session-"+r.BotID+"-"+strconv.FormatInt(r.ID, 10),
									r.Title,
									r.glyph(listCx),
									r.Title,
									s.botName(listCx, r.BotID)+" · "+stateLabel,
									i == 0,
									func() { s.selectAction(r.action().key()) },
								))
							}
							sections = append(sections, core.View{Style: core.Style{Gap: 4}, Children: []core.Node{header, sheetCard(listCx, rowNodes)}})
						}
						sections = append(sections, sheetCard(listCx, []core.Node{
							base.Button{
								TestID:  "sheet-all-sessions",
								Label:   locales.AllSessions(listCx),
								OnPress: func(core.PressEvent) { s.selectAction("sessions") },
								Style:   core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 12, Padding: core.Symmetric(12, 16), MinHeight: core.Pt(sizes.Target)},
								StyleFunc: func() core.Style {
									return core.Style{Pressed: &core.Style{Background: listCx.Palette().SurfacePressed}}
								},
								Children: []core.Node{
									core.Text{Content: locales.AllSessions(listCx), Style: core.Style{FontSize: sizes.Body, FontWeight: sizes.WeightName}, StyleFunc: ui.Colored(colors.Text)},
									ui.Icon(lucide.ChevronRight, 16, colors.Muted),
								},
							},
						}))
						return core.View{Style: core.Style{Gap: 16, Padding: core.Edges{Top: 4, Bottom: 16}}, Children: sections}
					}),
				},
			},
		},
	}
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

package main

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

type switcherSessionRow struct {
	session navigationSession
	depth   int
}

// switcherBotSessions returns the selected Bot's complete deduplicated history from the shared
// navigation model. A Session stays listed in every state, so a run that finishes updates in
// place instead of vanishing.
func switcherBotSessions(m navigationModel, botID string) []navigationSession {
	unique := make(map[string]navigationSession)
	for _, group := range m.SessionGroups {
		for _, row := range group.Sessions {
			if row.Kind == "Main" {
				continue
			}
			if row.BotID != botID && !slices.Contains(row.SourceBotIDs, botID) {
				continue
			}
			key := row.BotID + ":" + strconv.FormatInt(row.ID, 10)
			if _, ok := unique[key]; !ok {
				unique[key] = row
			}
		}
	}
	rows := make([]navigationSession, 0, len(unique))
	for _, row := range unique {
		rows = append(rows, row)
	}
	sortSwitcherSessions(rows)
	return rows
}

func sortSwitcherSessions(rows []navigationSession) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.UpdatedAt != b.UpdatedAt {
			return a.UpdatedAt > b.UpdatedAt
		}
		if a.ID != b.ID {
			return a.ID > b.ID
		}
		return a.BotID < b.BotID
	})
}

func switcherMatches(row navigationSession, query string) bool {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return true
	}
	return strings.Contains(strings.ToLower(row.Title), needle) ||
		strings.Contains(strings.ToLower(row.TaskKey), needle)
}

// switcherSessionRows renders the selected Bot's parent/child tree. A parent outside the list
// starts a root. Search matches title or Task key and returns a flat list, so deep matches stay
// visible without relying on a collapsed group.
func switcherSessionRows(m navigationModel, botID, query string) []switcherSessionRow {
	rows := switcherBotSessions(m, botID)
	if strings.TrimSpace(query) != "" {
		matched := make([]switcherSessionRow, 0, len(rows))
		for _, row := range rows {
			if switcherMatches(row, query) {
				matched = append(matched, switcherSessionRow{session: row, depth: 0})
			}
		}
		return matched
	}
	byKey := make(map[string]*switcherSessionRow, len(rows))
	for i := range rows {
		key := rows[i].BotID + ":" + strconv.FormatInt(rows[i].ID, 10)
		byKey[key] = &switcherSessionRow{session: rows[i]}
	}
	children := make(map[string][]*switcherSessionRow)
	roots := make([]*switcherSessionRow, 0, len(rows))
	for i := range rows {
		key := rows[i].BotID + ":" + strconv.FormatInt(rows[i].ID, 10)
		node := byKey[key]
		if rows[i].ParentID == 0 {
			roots = append(roots, node)
			continue
		}
		parentBot := cmp.Or(rows[i].ParentBotID, botID)
		parentKey := parentBot + ":" + strconv.FormatInt(rows[i].ParentID, 10)
		if _, ok := byKey[parentKey]; ok && parentKey != key {
			children[parentKey] = append(children[parentKey], node)
		} else {
			roots = append(roots, node)
		}
	}
	sortNodes := func(items []*switcherSessionRow) {
		sort.SliceStable(items, func(i, j int) bool {
			a, b := items[i].session, items[j].session
			if a.UpdatedAt != b.UpdatedAt {
				return a.UpdatedAt > b.UpdatedAt
			}
			if a.ID != b.ID {
				return a.ID > b.ID
			}
			return a.BotID < b.BotID
		})
	}
	sortNodes(roots)
	var out []switcherSessionRow
	var place func(node *switcherSessionRow, depth int, path map[string]bool)
	place = func(node *switcherSessionRow, depth int, path map[string]bool) {
		key := node.session.BotID + ":" + strconv.FormatInt(node.session.ID, 10)
		if path[key] {
			return
		}
		next := maps.Clone(path)
		next[key] = true
		out = append(out, switcherSessionRow{session: node.session, depth: depth})
		kids := children[key]
		sortNodes(kids)
		for _, child := range kids {
			place(child, depth+1, next)
		}
	}
	for _, root := range roots {
		place(root, 0, map[string]bool{})
	}
	return out
}

func switcherUnread(m navigationModel, botID string) []navigationSession {
	var unread []navigationSession
	for _, row := range switcherBotSessions(m, botID) {
		if row.Unread && row.canMarkRead() {
			unread = append(unread, row)
		}
	}
	return unread
}

func switcherMainSession(m navigationModel, botID string) (navigationSession, bool) {
	for _, group := range m.SessionGroups {
		for _, row := range group.Sessions {
			if row.Kind == "Main" && row.BotID == botID {
				return row, true
			}
		}
	}
	return navigationSession{}, false
}

func (s *workspaceShell) selectedSwitcherBot(fallback string) string {
	if s.switcherBot != nil {
		if id := s.switcherBot.Get(); id != "" {
			return id
		}
	}
	return fallback
}

func (s *workspaceShell) sessionSwitcherPanel(cx *core.Scope, mobile bool) core.Node {
	query := s.sessionsQuery
	if query == nil {
		query = core.NewSignal(cx, "")
	}
	if s.switcherBot == nil {
		s.switcherBot = core.NewSignal(cx, "")
	}
	selected := s.switcherBot
	routeBot := func() string {
		id := s.activeRoute().botID
		if id == "" {
			return cmp.Or(s.defaultBot(), "default")
		}
		return id
	}
	sizes := shellSizes(cx)
	colors := ui.ColorsOf(cx)
	titleID := "sessions-popover-title"
	if mobile {
		titleID = "sessions-sheet-title"
	}

	card := func(inner *core.Scope, children []core.Node) core.Node {
		return core.View{
			Style: core.Style{CornerRadius: sizes.RadiusGroup, BorderWidth: 1, Overflow: core.Hidden},
			StyleFunc: func() core.Style {
				return core.Style{Background: inner.Palette().Surface, BorderColor: inner.Palette().Border}
			},
			Children: children,
		}
	}
	separatorStyle := func() core.Style {
		return core.Style{Borders: core.Edges{Top: 1}, BorderColor: colors.Text().Faded(sizes.SeparatorAlpha)}
	}

	header := core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 8},
		Children: []core.Node{
			core.Dynamic(func(inner *core.Scope) core.Node {
				botID := s.selectedSwitcherBot(routeBot())
				title := locales.Sessions(inner)
				if notificationSegment(botID) {
					title = s.botName(inner, botID) + " " + title
				}
				return core.Text{TestID: titleID, Content: title, Role: core.RoleHeader, MaxLines: 1, Style: core.Style{FontSize: sizes.Title, FontWeight: sizes.WeightName}, StyleFunc: ui.Colored(colors.Text)}
			}),
			ui.Button{
				TestID:  "new-isolated-session",
				Icon:    lucide.Plus,
				Text:    locales.NewSession(cx),
				Variant: ui.ButtonPrimary,
				Style:   core.Style{MinHeight: core.Pt(sizes.Target), CornerRadius: sizes.RadiusPill},
				OnPress: func() { s.action(nativeAction{Action: "newSession", BotID: s.selectedSwitcherBot(routeBot())}) },
			},
		},
	}

	search := ui.Input{
		TestID:      "sheet-search",
		Label:       locales.SearchSessions(cx),
		Placeholder: locales.SearchSessions(cx),
		Value:       query.Get,
		OnChange:    query.Set,
		Style:       core.Style{MinHeight: core.Pt(sizes.Target), CornerRadius: sizes.RadiusField},
	}

	botPills := core.Dynamic(func(inner *core.Scope) core.Node {
		var pills []core.Node
		for _, bot := range s.model().Bots {
			if !notificationSegment(bot.ID) {
				continue
			}
			botID := bot.ID
			name := cmp.Or(bot.Name, bot.ID)
			selectedFunc := func() bool { return s.selectedSwitcherBot(routeBot()) == botID }
			pills = append(pills, base.Button{
				TestID:   "switcher-bot-" + botID,
				Label:    fmt.Sprintf("Show %s sessions", name),
				Selected: selectedFunc,
				OnPress: func(core.PressEvent) {
					selected.Set(botID)
					query.Set("")
				},
				Style: core.Style{
					Width:          core.Pt(sizes.Target),
					Height:         core.Pt(sizes.Target),
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
					CornerRadius:   sizes.Target / 2,
					FlexShrink:     core.NoShrink,
					Cursor:         core.CursorDefault,
				},
				StyleFunc: func() core.Style {
					st := core.Style{Hover: &core.Style{Background: ui.Alpha(colors.Text(), 0.06)}, FocusVisible: ui.FocusRing(inner, -2)}
					if selectedFunc() {
						st.Selected = &core.Style{BorderWidth: 2, BorderColor: colors.Accent()}
					}
					return st
				},
				Children: []core.Node{s.botAvatarNode(botID, 28)},
			})
		}
		return core.Scroll{
			Horizontal:    true,
			HideIndicator: true,
			NoShrink:      true,
			Style:         core.Style{MaxWidth: core.Pct(100)},
			Children:      []core.Node{core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4}, Children: pills}},
		}
	})

	scrollStyle := ui.FillRest
	if !mobile {
		scrollStyle = core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(80), MaxHeight: core.Pt(440)}
	}
	scroll := core.Scroll{
		TestID: "sheet-sessions",
		Style:  scrollStyle,
		Children: []core.Node{
			core.Dynamic(func(inner *core.Scope) core.Node {
				botID := s.selectedSwitcherBot(routeBot())
				q := query.Get()
				var sections []core.Node
				mainLabel := locales.MainChat(inner)
				if strings.TrimSpace(q) == "" || switcherMatches(navigationSession{Title: mainLabel}, q) {
					mainRow, hasMain := switcherMainSession(s.model(), botID)
					subtitle := ""
					if hasMain && mainRow.State != "" && mainRow.State != "idle" {
						_, _, status := sessionStatus(inner, api.SessionActivityState(mainRow.State))
						subtitle = status
					}
					mainKey := nativeAction{Action: "openSession", BotID: botID}.key()
					sections = append(sections, card(inner, []core.Node{
						base.Button{
							TestID:  "sheet-main-" + botID,
							Label:   mainLabel,
							OnPress: func(core.PressEvent) { s.selectAction(mainKey) },
							Style: core.Style{
								Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12,
								Padding: core.Symmetric(12, 16), MinHeight: core.Pt(sizes.RowMin),
							},
							StyleFunc: func() core.Style {
								return core.Style{Pressed: &core.Style{Background: inner.Palette().SurfacePressed}}
							},
							Children: []core.Node{
								s.botAvatarNode(botID, 28),
								core.View{Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(0), Gap: 2}), Children: []core.Node{
									core.Text{Content: mainLabel, MaxLines: 1, Style: core.Style{FontSize: sizes.Body, FontWeight: sizes.WeightName, TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(colors.Text)},
									core.Text{Content: cmp.Or(subtitle, s.botName(inner, botID)), MaxLines: 1, Style: core.Style{FontSize: sizes.Detail, TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(colors.Muted)},
								}},
								ui.Icon(lucide.ChevronRight, 16, colors.Muted),
							},
						},
					}))
				}
				unread := switcherUnread(s.model(), botID)
				if len(unread) > 0 && strings.TrimSpace(q) == "" {
					mark := unread
					sections = append(sections, core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Padding: core.Edges{Left: 4, Right: 4}},
						Children: []core.Node{
							core.Text{Content: locales.SessionUnread(inner), Style: core.Style{FontSize: sizes.Section, FontWeight: sizes.WeightName}, StyleFunc: ui.Colored(colors.Muted)},
							base.Button{
								TestID:  "sheet-mark-all-read",
								Label:   locales.MarkAllSessionsRead(inner),
								OnPress: func(core.PressEvent) { s.markSessionsSeen(inner, mark) },
								Style:   core.Style{MinHeight: core.Pt(sizes.Target), Padding: core.Symmetric(0, 8), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Cursor: core.CursorDefault},
								Children: []core.Node{
									core.Text{Content: "Mark all read", Style: core.Style{FontSize: sizes.Detail, FontWeight: sizes.WeightName}, StyleFunc: ui.Colored(colors.Muted)},
								},
							},
						},
					})
				}
				rows := switcherSessionRows(s.model(), botID, q)
				if len(rows) > 0 {
					rowNodes := make([]core.Node, 0, len(rows))
					for i, entry := range rows {
						session := entry.session
						sessionID := session.BotID + "-" + strconv.FormatInt(session.ID, 10)
						_, _, stateLabel := sessionStatus(inner, api.SessionActivityState(session.State))
						statusText := stateLabel
						if session.Unread {
							statusText += " · " + locales.SessionUnread(inner)
						}
						subtitleParts := []string{}
						if session.TaskKey != "" {
							subtitleParts = append(subtitleParts, session.TaskKey)
						}
						subtitleParts = append(subtitleParts, statusText)
						if session.BotID != botID {
							subtitleParts = append(subtitleParts, s.botName(inner, session.BotID))
						}
						title := cmp.Or(session.Title, "Session #"+strconv.FormatInt(session.ID, 10))
						label := title + ", " + statusText + ", " + s.botName(inner, session.BotID)
						button := base.Button{
							TestID:  "session-" + sessionID,
							Label:   label,
							OnPress: func(core.PressEvent) { s.selectAction(session.action().key()) },
							Style: core.Style{
								Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8,
								Padding:   core.Edges{Left: core.Points(12 + entry.depth*16), Right: 12, Top: 8, Bottom: 8},
								MinHeight: core.Pt(sizes.RowMin), FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0),
							},
							StyleFunc: func() core.Style {
								return core.Style{Pressed: &core.Style{Background: inner.Palette().SurfacePressed}}
							},
							Children: []core.Node{
								session.glyph(inner),
								core.View{Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(0), Gap: 2}), Children: []core.Node{
									core.Text{Content: title, MaxLines: 1, Style: core.Style{FontSize: sizes.Body, FontWeight: sizes.WeightName, TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(colors.Text)},
									core.Text{Content: strings.Join(subtitleParts, " · "), MaxLines: 1, Style: core.Style{FontSize: sizes.Detail, TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(colors.Muted)},
								}},
							},
						}
						var rowNode core.Node = button
						if session.canMarkRead() {
							rowNode = core.View{
								Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, MinHeight: core.Pt(sizes.RowMin)},
								Children: []core.Node{
									button,
									ui.IconButton{
										TestID:   "switcher-mark-read-" + sessionID,
										Label:    locales.MarkSessionRead(inner),
										Icon:     lucide.Check,
										Size:     sizes.Target,
										IconSize: 16,
										OnPress:  func() { s.markSessionsSeen(inner, []navigationSession{session}) },
									},
								},
							}
						}
						if i > 0 {
							rowNode = core.View{
								Style:     separatorStyle(),
								StyleFunc: func() core.Style { return separatorStyle() },
								Children:  []core.Node{rowNode},
							}
						}
						rowNodes = append(rowNodes, rowNode)
					}
					sections = append(sections, card(inner, rowNodes))
				} else if strings.TrimSpace(q) != "" {
					sections = append(sections, core.Text{Content: "No matching sessions.", Style: core.Style{FontSize: sizes.Detail}, StyleFunc: ui.Colored(colors.Muted)})
				}
				footer := base.Button{
					TestID:  "sheet-all-sessions",
					Label:   locales.AllSessions(inner),
					OnPress: func(core.PressEvent) { s.action(nativeAction{Action: "openAllSessions", BotID: botID}) },
					Style: core.Style{
						Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 12,
						Padding: core.Symmetric(12, 16), MinHeight: core.Pt(sizes.Target),
					},
					StyleFunc: func() core.Style {
						return core.Style{Pressed: &core.Style{Background: inner.Palette().SurfacePressed}}
					},
					Children: []core.Node{
						core.Text{Content: locales.AllSessions(inner), Style: core.Style{FontSize: sizes.Body, FontWeight: sizes.WeightName}, StyleFunc: ui.Colored(colors.Text)},
						ui.Icon(lucide.ChevronRight, 16, colors.Muted),
					},
				}
				sections = append(sections, card(inner, []core.Node{footer}))
				return core.View{Style: core.Style{Gap: 12, Padding: core.Edges{Bottom: 12}}, Children: sections}
			}),
		},
	}

	panelStyle := core.Style{FlexGrow: 1, MinHeight: core.Pt(0), Gap: 8, Padding: core.All(12)}
	if mobile {
		panelStyle.Padding = core.Edges{Left: 12, Right: 12, Bottom: 12, Top: 4}
	} else {
		panelStyle.MaxHeight = core.Pt(600)
	}
	return core.View{TestID: "session-switcher", Style: panelStyle, Children: []core.Node{header, search, botPills, scroll}}
}

func (s *workspaceShell) sessionSwitcherPopover(cx *core.Scope, trigger core.Node, labelFunc func() string, botID string) core.Node {
	colors := ui.ColorsOf(cx)
	if s.switcherPopoverOpen == nil {
		s.switcherPopoverOpen = core.NewSignal(cx, false)
	}
	open := s.switcherPopoverOpen
	return base.Popover{
		TestID:       "bot-header-menu",
		Open:         open.Get,
		OnOpenChange: func(v bool, _ base.Reason) { open.Set(v) },
		Placement:    core.PlaceBottom,
		Align:        core.AlignStart,
		Offset:       4,
		Margin:       8,
		LabelFunc:    labelFunc,
		Trigger:      trigger,
		PopupStyle:   core.Style{Padding: core.All(0), Gap: 0, Width: core.Pt(384), MaxWidth: core.Pt(384)},
		PopupStyleFunc: func() core.Style {
			return ui.FinOf(cx).Menu().Over(core.Style{CornerRadius: ui.RadiusCard, BorderWidth: 1, Color: colors.Text()})
		},
		OnPress: func() bool {
			if !open.GetUntracked() {
				s.prepareSwitcher(botID)
			}
			return true
		},
		Children: []core.Node{
			core.Show{
				When: func() bool { return open.Get() },
				Then: func(inner *core.Scope) core.Node { return s.sessionSwitcherPanel(inner, false) },
			},
		},
	}
}

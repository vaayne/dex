package main

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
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

func (s *workspaceShell) bots(cx *core.Scope) core.Node {
	sizes := shellSizes(cx)
	colors := ui.ColorsOf(cx)
	separator := func() core.Color { return colors.Text().Faded(sizes.SeparatorAlpha) }
	rows := core.Each(s.store.bots.Get, func(b api.Bot) string { return b.ID }, func(row *core.Scope, bot func() api.Bot, index func() int) core.Node {
		name := func() string { b := bot(); return cmp.Or(b.Name, b.ID) }
		id := bot().ID
		main := nativeRoute{kind: routeChat, botID: id}
		menuOpen := core.NewSignal(row, false)
		trigger := base.Button{
			TestID: "bot-" + id, LabelFunc: name,
			OnPress: func(core.PressEvent) {
				if !menuOpen.GetUntracked() {
					s.open(main)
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
					var latest int64
					var preview string
					unread := 0
					if a := s.store.attention.Get(); a != nil {
						for _, session := range a.Sessions {
							if session.BotId != id {
								continue
							}
							if activityUnread(api.SessionActivityState(session.State)) {
								unread++
							}
							at := max(*cmp.Or(session.LastActivityAt, new(int64)), *cmp.Or(session.Since, new(int64)))
							if at >= latest {
								latest = at
								preview = session.Title
							}
						}
					}
					status := s.store.botStatus(bot())
					switch status {
					case "needs":
						preview = locales.NeedsAttention(row)
					case "working":
						preview = locales.QuickAskWorking(row)
					}
					line := core.Style{FontSize: sizes.Detail, TextOverflow: core.EllipsizeTail}
					nodes := core.Group{core.View{Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(0), Gap: 2}), Children: []core.Node{
						core.Text{ContentFunc: name, MaxLines: 1, Style: core.Style{FontSize: sizes.Body, FontWeight: sizes.WeightName, TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(colors.Text)},
						core.Text{Content: cmp.Or(preview, locales.MainChat(row)), MaxLines: 1, Style: line, StyleFunc: ui.Colored(colors.Muted)},
					}}}
					if latest > 0 {
						nodes = append(nodes, core.Text{Content: compactAgo(latest, s.store.now()), MaxLines: 1, Style: line, StyleFunc: ui.Colored(colors.Muted)})
					}
					if unread > 0 {
						nodes = append(nodes, ui.Badge{Text: attentionBadge(unread), Variant: ui.BadgeAccent})
					}
					if status != "" {
						tint := colors.Up
						switch status {
						case "needs":
							tint = colors.Warn
						case "failed":
							tint = colors.Danger
						}
						nodes = append(nodes, core.View{Style: core.Style{Width: core.Pt(10), Height: core.Pt(10), CornerRadius: 5}, StyleFunc: ui.Filled(tint)})
					}
					return nodes
				}),
			},
		}
		items := []core.Node{}
		for _, item := range []routeLabel{
			{locales.MainChat, main},
			{locales.AllSessions, nativeRoute{kind: routeSessions, botID: id}},
			{locales.Automations, workspaceWebRoute(automationsPath + "?bot=" + url.QueryEscape(id))},
			{locales.Artifacts, workspaceWebRoute(artifactsPath + "?bot=" + url.QueryEscape(id))},
			{locales.BotSettings, workspaceWebRoute("/b/" + id + "/bot")},
		} {
			items = append(items, ui.MenuItem{Text: item.label(row), OnSelect: func() { s.open(item.route) }})
		}
		// A long press also releases the row button. Keep the menu open on release.
		return ui.ContextMenu{Open: menuOpen.Get, OnOpenChange: func(open bool, _ base.Reason) { menuOpen.Set(open) }, Trigger: trigger, Children: items}
	})
	search := base.Button{TestID: "mobile-search", Label: locales.Search(cx), OnPress: func(core.PressEvent) { s.search.Set(true) }, Style: core.Style{MinHeight: core.Pt(sizes.Target), JustifyContent: core.JustifyCenter}, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Symmetric(0, 12), Height: core.Pt(sizes.FieldHeight), CornerRadius: sizes.RadiusField}, StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().SurfaceHover} }, Children: []core.Node{
			ui.Icon(lucide.Search, sizes.HeaderIcon, colors.Muted), core.Text{Content: locales.Search(cx), Style: core.Style{FontSize: sizes.Body}, StyleFunc: ui.Colored(colors.Text)},
		}},
	}}
	list := viewScroll("bots-view", search, core.View{Style: core.Style{CornerRadius: sizes.RadiusGroup, Overflow: core.Hidden}, StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Surface} }, Children: []core.Node{rows}})
	refreshing := core.NewSignal(cx, false)
	list.Ref = &s.botsScroll
	list.Refreshing = refreshing.Get
	list.OnRefresh = func() {
		if !refreshing.GetUntracked() {
			refreshing.Set(true)
			s.store.refreshBots(func() { refreshing.Set(false) })
		}
	}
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
				s.open(nativeRoute{kind: routeChat, botID: bot.ID})
			}
		})
	}
	return viewDialog(cx, locales.CreateBot(cx), s.createBot, action.busy.Get, []core.Node{
		ui.Input{Label: locales.BotName(cx), Placeholder: locales.BotName(cx), TestID: "bot-name", Value: name.Get, OnChange: name.Set, AutoFocus: true},
		ui.Input{Label: locales.Instructions(cx), Placeholder: locales.Instructions(cx), TestID: "bot-instructions", Value: instructions.Get, OnChange: instructions.Set, Multiline: true, Style: core.Style{MinHeight: core.Pt(90)}},
		action.feedback(),
	}, []core.Node{ui.Button{Text: locales.CreateBot(cx), TestID: "submit-bot", OnPress: create, Disabled: func() bool { return action.busy.Get() || strings.TrimSpace(name.Get()) == "" }}})
}

type botSessions struct {
	bot      api.Bot
	sessions []api.Session
	problem  string
}

type ownedSession struct {
	api.Session
	key     sessionKey
	sources []string
	botName string
	parent  string
}

func mergeSessions(lists []botSessions) []ownedSession {
	var rows []ownedSession
	seen := map[sessionKey]int{}
	bots := map[string]string{}
	parents := map[int64]string{}
	for _, list := range lists {
		bots[list.bot.ID] = list.bot.Name
		for _, row := range list.sessions {
			key := sessionKey{sessionOwner(row, list.bot.ID), row.Id}
			parentTitle := cmp.Or(readableSessionTitle(row.Title), "New session")
			if row.Main {
				parentTitle = "Main"
			}
			parents[row.Id] = parentTitle
			if pos, ok := seen[key]; ok {
				rows[pos].sources = append(rows[pos].sources, list.bot.ID)
				if key.BotID == list.bot.ID {
					rows[pos].Session = row
				}
				continue
			}
			seen[key] = len(rows)
			rows = append(rows, ownedSession{Session: row, key: key, sources: []string{list.bot.ID}})
		}
	}
	for i := range rows {
		row := &rows[i]
		row.botName = cmp.Or(bots[row.key.BotID], row.key.BotID)
		if row.ParentId != nil {
			row.parent = cmp.Or(parents[*row.ParentId], *cmp.Or(row.ParentBotName, new("")), "a session")
		}
	}
	slices.SortStableFunc(rows, func(a, b ownedSession) int { return cmp.Compare(b.UpdatedAt, a.UpdatedAt) })
	return rows
}

func (s *workspaceShell) sessions(cx *core.Scope, active func() nativeRoute) core.Node {
	sessions := watchView(cx, s, "sessions", func(ctx context.Context) ([]botSessions, error) {
		bots, err := s.client.ListBots(ctx)
		if err != nil {
			return nil, err
		}
		lists := make([]botSessions, len(bots))
		var wg sync.WaitGroup
		for i, bot := range bots {
			wg.Go(func() {
				list := botSessions{bot: bot}
				main, mainErr := s.client.GetMainSession(ctx, bot.ID)
				if mainErr == nil {
					list.sessions = append(list.sessions, main)
				}
				data, listErr := loadJSON[api.SessionList](ctx, s.client, botPath(bot.ID)+"/sessions")
				if listErr == nil {
					list.sessions = append(list.sessions, data.Sessions...)
				}
				if err := errors.Join(mainErr, listErr); err != nil {
					list.problem = viewError(err)
				}
				lists[i] = list
			})
		}
		wg.Wait()
		return lists, nil
	})
	s.store.listen(cx, "bots", sessions.refresh)
	query := core.NewSignal(cx, "")
	kind := core.NewSignal(cx, "All kinds")
	all := core.NewMemoFunc(cx, func() []ownedSession {
		if rows := sessions.value.Get(); rows != nil {
			return mergeSessions(*rows)
		}
		return nil
	}, nil).Get
	match := func(row ownedSession, filter string) bool {
		return filter == "" || row.key.BotID == filter || slices.Contains(row.sources, filter)
	}
	rowKind := func(row ownedSession) string {
		switch {
		case row.Main:
			return "Main"
		case row.Channel == "automation":
			return "Automation"
		case row.Channel == "web":
			return "Session"
		default:
			return "Channel"
		}
	}
	action := newViewAction(cx, s)
	pending := make(map[string]string)
	forkEntries := make(map[string]int64)
	run := func(op string, session ownedSession) {
		targetBot := session.key.BotID
		path := sessionPath(targetBot, session.Id)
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
				sessions.refresh()
				if fork.SessionId > 0 {
					s.open(nativeRoute{kind: routeChat, botID: targetBot, sessionID: fork.SessionId})
				}
			}
		})
	}
	itemRow := func(row *core.Scope, read func() ownedSession, _ func() int) core.Node {
		open := func() {
			c := read()
			r := c.key.route()
			if c.Main {
				r.sessionID = 0
			}
			s.open(r)
		}
		menu := ui.Menu{TestID: "session-actions-" + strconv.FormatInt(read().Id, 10), Trigger: ui.Button{Icon: lucide.Ellipsis, Label: locales.SessionActions(row), Variant: ui.ButtonGhost}, Children: []core.Node{core.Dynamic(func(*core.Scope) core.Node {
			c := read()
			item := func(label, op string, disabled bool) core.Node {
				return ui.MenuItem{Text: label, Disabled: func() bool { return disabled }, OnSelect: func() {
					if op != "clear" {
						run(op, c)
						return
					}
					row.ShowAlert(core.AlertConfig{Title: locales.ClearMain(row), Message: locales.ClearMainConfirm(row), Cancelable: true, Actions: []core.AlertAction{{Label: locales.NavCancel(row)}, {Label: locales.ClearMain(row)}}}, func(i int) {
						if i == 1 {
							run(op, c)
						}
					})
				}}
			}
			nodes := []core.Node{item(locales.ForkSession(row), "fork", false), item(locales.CompactSession(row), "compact", c.Busy)}
			if c.Main {
				nodes = append(nodes, item(locales.ClearMain(row), "clear", c.Busy))
			}
			return core.View{Children: nodes}
		})}}
		status := func() (func() *core.SVG, func() core.Color, string) {
			return sessionStatus(row, sessionState(read().Session, s.store.now()))
		}
		return ui.FormRow{
			LeadingWidth: 20,
			Leading: core.Dynamic(func(inner *core.Scope) core.Node {
				return sessionStatusIcon(inner, sessionState(read().Session, s.store.now()), 14)
			}),
			TitleFunc: func() string { return sessionName(row, read().Session) },
			LabelFunc: func() string {
				_, _, label := status()
				return sessionName(row, read().Session) + ", " + label
			},
			DetailFunc: func() string {
				c := read()
				_, _, label := status()
				label = c.botName + " · " + label
				if c.parent != "" {
					label += " · Started by " + c.parent
				}
				if slices.ContainsFunc(s.recents.rows.Get(), func(visit recentVisit) bool { return visit.sessionKey == c.key }) {
					label += " · Recently opened"
				}
				if c.UpdatedAt > 0 {
					label += " · " + time.UnixMilli(c.UpdatedAt).Format("Jan 2, 15:04")
				}
				return label
			}, OnPress: open, Control: menu,
		}
	}
	filterRows := func() []ownedSession {
		var out []ownedSession
		filter, needle, selectedKind := active().botID, strings.ToLower(strings.TrimSpace(query.Get())), kind.Get()
		for _, row := range all() {
			if match(row, filter) && (selectedKind == "All kinds" || rowKind(row) == selectedKind) &&
				(strings.Contains(strings.ToLower(sessionName(cx, row.Session)), needle) || strings.Contains(strings.ToLower(row.botName), needle)) {
				out = append(out, row)
			}
		}
		return out
	}
	key := func(row ownedSession) sessionKey { return row.key }
	menu := func(id string, label func() string, items core.Node) core.Node {
		return ui.Menu{TestID: id, LabelFunc: label, Trigger: ui.Button{TextFunc: label, Icon: lucide.ChevronDown, Variant: ui.ButtonGhost}, Children: []core.Node{items}}
	}
	botLabel := func() string {
		if id := active().botID; id != "" {
			return s.botName(cx, id)
		}
		return "All bots"
	}
	filters := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6}, Children: []core.Node{
		menu("sessions-bot-filter", botLabel, core.Dynamic(func(*core.Scope) core.Node {
			item := func(id, name string) core.Node {
				count := 0
				for _, row := range all() {
					if match(row, id) {
						count++
					}
				}
				return ui.MenuItem{Text: name + " · " + strconv.Itoa(count), Checked: func() bool { return active().botID == id }, OnSelect: func() { s.open(nativeRoute{kind: routeSessions, botID: id}) }}
			}
			items := []core.Node{item("", "All bots")}
			if lists := sessions.value.Get(); lists != nil {
				for _, list := range *lists {
					items = append(items, item(list.bot.ID, list.bot.Name))
				}
			}
			return core.Group(items)
		})),
		menu("sessions-kind-filter", kind.Get, core.Dynamic(func(*core.Scope) core.Node {
			var items []core.Node
			for _, name := range []string{"All kinds", "Main", "Session", "Automation", "Channel"} {
				items = append(items, ui.MenuItem{Text: name, Checked: func() bool { return kind.Get() == name }, OnSelect: func() { kind.Set(name) }})
			}
			return core.Group(items)
		})),
	}}
	problems := core.Dynamic(func(cx *core.Scope) core.Node {
		var notices []core.Node
		if lists := sessions.value.Get(); lists != nil {
			for _, list := range *lists {
				if list.problem != "" {
					notices = append(notices, core.Text{Content: "Could not load sessions for " + list.bot.Name + ": " + list.problem, Style: ui.TypeCaption, StyleFunc: ui.Colored(ui.ColorsOf(cx).Danger)})
				}
			}
		}
		if len(notices) > 0 {
			notices = append(notices, ui.Button{Text: locales.Retry(cx), OnPress: sessions.refresh})
		}
		return core.Group(notices)
	})
	return viewScroll("sessions-view", ui.Input{TestID: "sessions-search", Label: "Search sessions", Placeholder: "Search title or Bot name", Value: query.Get, OnChange: query.Set}, filters,
		action.feedback(), sessions.feedback(cx), problems,
		ui.FormSection{Children: []core.Node{core.Each(filterRows, key, itemRow)}})
}

func sessionName(cx *core.Scope, c api.Session) string {
	if c.Main {
		return locales.MainChat(cx)
	}
	return cmp.Or(readableSessionTitle(c.Title), "Session #"+strconv.FormatInt(c.Id, 10))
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
		page, err := s.client.history(ctx, path, before)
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

package main

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

func taskClosed(task api.TaskSummary) bool {
	return task.Status == api.TaskStatusDone || task.Status == api.TaskStatusCancelled
}

func (s *workspaceShell) board(cx *core.Scope, filter string) core.Node {
	tasks := watchView(cx, s, "board", func(ctx context.Context) (api.TaskList, error) {
		return loadJSON[api.TaskList](ctx, s.client, "/api/tasks?includeClosed=true")
	})
	title := core.NewSignal(cx, "")
	assignee := core.NewSignal(cx, filter)
	chosen := func() string { return cmp.Or(assignee.Get(), s.defaultBot()) }
	completed := core.NewSignal(cx, false)
	action := newViewAction(cx, s)
	attach := core.NewSignal[*api.HeldEvent](cx, nil)
	attachOpen := core.NewSignal(cx, false)
	attachTask := core.NewSignal(cx, "")
	openTask := func(key string) { s.open(nativeRoute{kind: routeTask, taskKey: key}) }
	post := func(path string, body any) {
		action.run(func(ctx context.Context) error { return s.client.doJSON(ctx, http.MethodPost, path, body, nil) }, nil)
	}
	add := func() {
		input := api.TaskCreate{Title: strings.TrimSpace(title.Get()), AssigneeBotId: chosen()}
		if input.Title == "" || input.AssigneeBotId == "" {
			return
		}
		action.run(func(ctx context.Context) error {
			return s.client.doJSON(ctx, http.MethodPost, "/api/tasks", input, nil)
		}, func(err error) {
			if err == nil {
				title.Set("")
				tasks.refresh()
			}
		})
	}
	var filterChip core.Node
	if filter != "" {
		filterChip = ui.Button{TextFunc: func() string { return s.botName(filter) + " · " + locales.ClearFilter(cx) }, Variant: ui.ButtonSecondary, OnPress: func() { s.open(nativeRoute{kind: routeBoard}) }}
	}
	picker := ui.Select[string]{Value: attachTask.Get, OnChange: attachTask.Set, Placeholder: locales.ChooseTask(cx), OptionsFunc: func() []ui.Option[string] {
		var options []ui.Option[string]
		if list := tasks.value.Get(); list != nil {
			for _, task := range list.Tasks {
				if !taskClosed(task) {
					options = append(options, ui.Option[string]{Value: task.Id, Label: task.Key + " · " + task.Title + " · " + s.botName(task.AssigneeBotId)})
				}
			}
		}
		return options
	}}
	attachDialog := viewDialog(cx, locales.AttachEvent(cx), attachOpen, action.busy.Get, []core.Node{picker, action.feedback()}, []core.Node{
		ui.Button{Text: locales.AttachEvent(cx), Disabled: func() bool { return action.busy.Get() || attachTask.Get() == "" }, OnPress: func() {
			held, id, list := attach.Get(), attachTask.Get(), tasks.value.Get()
			if held == nil || list == nil {
				return
			}
			for _, task := range list.Tasks {
				if task.Id == id && !taskClosed(task) {
					input := api.AttachHeldEventJSONRequestBody{BotId: task.AssigneeBotId, TaskId: task.Id}
					action.run(func(ctx context.Context) error {
						return s.client.doJSON(ctx, http.MethodPost, "/api/events/held/"+url.PathEscape(held.Id)+"/attach", input, nil)
					}, func(err error) {
						if err == nil {
							attachOpen.Set(false)
						}
					})
					return
				}
			}
		}},
	})
	matches := func(id string) bool { return filter == "" || id == filter }
	type attentionRow struct {
		key, title, bot string
		route           nativeRoute
	}
	stableRows := core.Each(func() []attentionRow {
		var rows []attentionRow
		if a := s.store.attention.Get(); a != nil {
			for _, q := range a.Sessions {
				if q.Question != nil && matches(q.BotId) {
					rows = append(rows, attentionRow{"question:" + q.Question.Id, q.Question.Text, q.BotId, routeForQuestion(q)})
				}
			}
			for _, r := range a.TaskReviews {
				if matches(r.AssigneeBotId) {
					rows = append(rows, attentionRow{"review:" + r.Key, r.Key + " · " + r.Title, r.AssigneeBotId, nativeRoute{kind: routeTask, taskKey: r.Key}})
				}
			}
			for _, a := range a.Automations {
				if a.Setup && matches(a.BotId) {
					rows = append(rows, attentionRow{"automation:" + a.BotId + ":" + a.Id, a.Name + " · " + locales.AutomationSetup(cx), a.BotId, workspaceWebRoute("/b/" + a.BotId + "/automations")})
				}
			}
		}
		return rows
	}, func(r attentionRow) string { return r.key }, func(_ *core.Scope, r func() attentionRow, _ func() int) core.Node {
		return ui.FormRow{TitleFunc: func() string { return r().title }, DetailFunc: func() string { return s.botName(r().bot) }, OnPress: func() { s.open(r().route) }}
	})
	return viewScroll("board-view", filterChip,
		ui.FormSection{Title: locales.AddTask(cx), Children: []core.Node{
			ui.Input{Value: title.Get, OnChange: title.Set, Placeholder: locales.TaskTitle(cx), Label: locales.TaskTitle(cx), TestID: "task-title", OnSubmit: func(v string) { title.Set(v); add() }},
			s.botPicker(cx, chosen, assignee.Set), ui.Button{Text: locales.AddTask(cx), OnPress: add, Disabled: func() bool { return action.busy.Get() || strings.TrimSpace(title.Get()) == "" || chosen() == "" }},
		}}, action.feedback(), tasks.feedback(cx), attachDialog,
		focalCard(cx, "board-needs-you", core.Text{Content: locales.NeedsYou(cx), Role: core.RoleHeader, Style: ui.TypeTitle, StyleFunc: ui.Colored(ui.ColorsOf(cx).Accent)},
			core.Show{When: func() bool {
				count, _ := attentionForBot(s.store.attention.Get(), filter)
				if held := s.store.held.Get(); filter == "" && held != nil {
					count += int(held.Total)
				}
				return count == 0
			}, Then: func(*core.Scope) core.Node { return core.Text{Content: locales.NoItems(cx), Style: ui.TypeCaption} }}, stableRows,
			core.Dynamic(func(cx *core.Scope) core.Node {
				var needs []core.Node
				if a := s.store.attention.Get(); a != nil {
					for _, r := range a.Results {
						if matches(r.BotId) {
							path := "/api/automations/results/" + url.PathEscape(r.RunId)
							needs = append(needs, core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
								ui.FormRow{Title: cmp.Or(r.Summary, r.AutomationName), Detail: s.botName(r.BotId), OnPress: func() { s.open(workspaceWebRoute("/board/results/" + r.RunId)) }},
								core.View{Style: core.Style{Direction: core.Row, Gap: 6}, Children: []core.Node{
									ui.Button{Text: locales.MarkRead(cx), Variant: ui.ButtonGhost, Disabled: action.busy.Get, OnPress: func() { post(path+"/read", nil) }},
									ui.Button{Text: locales.Dismiss(cx), Variant: ui.ButtonGhost, Disabled: action.busy.Get, OnPress: func() { post(path+"/dismiss", nil) }},
								}},
							}})
						}
					}
				}
				if held := s.store.held.Get(); filter == "" && held != nil {
					for _, event := range held.Events {
						needs = append(needs, core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
							ui.FormRow{Title: cmp.Or(event.Content, event.EventType), Detail: locales.HeldEvent(cx), TitleMaxLines: 3},
							core.View{Style: core.Style{Direction: core.Row, Gap: 6}, Children: []core.Node{
								ui.Button{Text: locales.AttachEvent(cx), Variant: ui.ButtonSecondary, Disabled: action.busy.Get, OnPress: func() { attach.Set(&event); attachTask.Set(""); attachOpen.Set(true) }},
								ui.Button{Text: locales.Dismiss(cx), Variant: ui.ButtonGhost, Disabled: action.busy.Get, OnPress: func() { post("/api/events/held/"+url.PathEscape(event.Id)+"/dismiss", nil) }},
							}},
						}})
					}
				}
				return core.View{Style: core.Style{Gap: 8}, Children: needs}
			})), core.Dynamic(func(cx *core.Scope) core.Node {
			lanes := [4][]core.Node{}
			if list := tasks.value.Get(); list != nil {
				for _, task := range list.Tasks {
					if filter != "" && task.AssigneeBotId != filter {
						continue
					}
					lane := 1
					switch {
					case taskClosed(task):
						lane = 3
					case task.Blocked:
						lane = 0
					case task.Status == api.TaskStatusBacklog:
						lane = 2
					}
					lanes[lane] = append(lanes[lane], ui.FormRow{Title: task.Key + " · " + task.Title, DetailFunc: func() string { return s.botName(task.AssigneeBotId) + " · " + taskStatus(cx, task.Status) }, OnPress: func() { openTask(task.Key) }})
				}
			}
			titles := []string{locales.Blocked(cx), locales.Active(cx), locales.Later(cx), locales.Completed(cx)}
			sections := []core.Node{}
			for i, title := range titles {
				if i == 3 {
					sections = append(sections, ui.Button{Text: title, Variant: ui.ButtonGhost, OnPress: func() { completed.Set(!completed.Get()) }})
					if !completed.Get() {
						continue
					}
				}
				rows := lanes[i]
				if len(rows) == 0 {
					rows = []core.Node{ui.FormRow{Title: locales.NoItems(cx)}}
				}
				sections = append(sections, ui.FormSection{Title: title, Children: rows})
			}
			return core.View{Style: core.Style{Gap: 14}, Children: sections}
		}))
}

func taskStatus(cx *core.Scope, status api.TaskStatus) string {
	switch status {
	case api.TaskStatusBacklog:
		return locales.Later(cx)
	case api.TaskStatusReady:
		return locales.Ready(cx)
	case api.TaskStatusInProgress:
		return locales.Active(cx)
	case api.TaskStatusInReview:
		return locales.InReview(cx)
	case api.TaskStatusDone:
		return locales.Completed(cx)
	case api.TaskStatusCancelled:
		return locales.Cancelled(cx)
	}
	return string(status)
}

func (s *workspaceShell) taskDetail(cx *core.Scope, key string) core.Node {
	path := "/api/tasks/" + url.PathEscape(key)
	data := watchView(cx, s, "board", func(ctx context.Context) (api.TaskDetail, error) {
		return loadJSON[api.TaskDetail](ctx, s.client, path)
	})
	note := core.NewSignal(cx, "")
	conflictAt := core.NewSignal(cx, int64(0))
	warning := core.NewSignal(cx, false)
	action := newViewAction(cx, s)
	return viewScroll("task-view", data.feedback(cx), core.Show{When: warning.Get, Then: func(cx *core.Scope) core.Node {
		return core.Text{Content: locales.ReviewConflict(cx), TestID: "review-conflict", Style: ui.TypeBody, LiveRegion: core.LiveRegionPolite, StyleFunc: ui.Colored(ui.ColorsOf(cx).Danger)}
	}}, action.feedback(), core.Dynamic(func(cx *core.Scope) core.Node {
		detail := data.value.Get()
		if detail == nil {
			return nil
		}
		t := detail.Task
		nodes := []core.Node{
			core.Text{Content: t.Key + " · " + t.Title, Role: core.RoleHeader, Style: ui.TypeHeading},
			core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8}, Children: []core.Node{
				ui.Badge{Text: taskStatus(cx, t.Status)}, core.Text{ContentFunc: func() string { return s.botName(t.AssigneeBotId) }, Style: ui.TypeBody},
			}},
		}
		if t.PrimarySession != nil && t.PrimarySession.SessionId > 0 {
			c := *t.PrimarySession
			nodes = append(nodes, ui.Button{Text: locales.OpenSession(cx), OnPress: func() { s.open(nativeRoute{kind: routeChat, botID: c.BotId, sessionID: c.SessionId}) }})
		}
		// The task creation entry holds the description when there is a note.
		for _, e := range detail.Entries {
			if e.Kind == api.TaskEntryKind("note") && e.Seq == 1 {
				nodes = append(nodes, s.markdown(cx, func() string { return e.Content }, false))
				break
			}
		}
		return core.View{Style: core.Style{Gap: 12}, Children: nodes}
	}), core.Show{When: func() bool {
		detail := data.value.Get()
		return detail != nil && detail.Task.Status == api.TaskStatusInReview && detail.Task.ReviewerKind == api.TaskReviewerKindOwner
	}, Then: func(cx *core.Scope) core.Node {
		// Keep the editor mounted while the task refreshes in the background.
		disabled := func() bool {
			detail := data.value.Get()
			return detail == nil || action.busy.Get() || conflictAt.Get() == detail.Task.ReviewSeq
		}
		submit := func(decision api.TaskReviewDecision) {
			if disabled() {
				return
			}
			seq := data.value.Get().Task.ReviewSeq
			input := api.TaskReview{Decision: decision, ReviewSeq: &seq}
			if decision == api.TaskReviewDecisionRequestChanges {
				trim := strings.TrimSpace(note.Get())
				if trim == "" {
					return
				}
				input.Note = &trim
			}
			action.run(func(ctx context.Context) error {
				return s.client.doJSON(ctx, http.MethodPost, path+"/review", input, nil)
			}, func(err error) {
				if _, ok := errors.AsType[*workspaceConflictError](err); ok {
					conflictAt.Set(seq)
					warning.Set(true)
					action.problem.Set("")
					note.Set("")
					data.refresh()
				} else if err == nil {
					warning.Set(false)
					note.Set("")
					data.refresh()
				}
			})
		}
		return focalCard(cx, "task-review", core.Text{Content: locales.OwnerReview(cx), Role: core.RoleHeader, Style: ui.TypeTitle},
			ui.Button{Text: locales.Approve(cx), Disabled: disabled, OnPress: func() { submit(api.TaskReviewDecisionApprove) }},
			ui.Input{Label: locales.ReviewNote(cx), Placeholder: locales.ReviewNote(cx), TestID: "review-note", Value: note.Get, OnChange: note.Set, Multiline: true},
			ui.Button{Text: locales.RequestChanges(cx), Variant: ui.ButtonSecondary, Disabled: func() bool { return disabled() || strings.TrimSpace(note.Get()) == "" }, OnPress: func() { submit(api.TaskReviewDecisionRequestChanges) }},
		)
	}}, core.Dynamic(func(cx *core.Scope) core.Node {
		detail := data.value.Get()
		if detail == nil {
			return nil
		}
		var nodes []core.Node
		if len(detail.Dependencies) > 0 {
			section := ui.FormSection{Title: locales.Dependencies(cx)}
			for _, dep := range detail.Dependencies {
				section.Children = append(section.Children, ui.FormRow{Title: dep.Key + " · " + dep.Title, OnPress: func() { s.open(nativeRoute{kind: routeTask, taskKey: dep.Key}) }})
			}
			nodes = append(nodes, section)
		}
		if len(detail.Sessions) > 0 {
			section := ui.FormSection{Title: locales.Sessions(cx)}
			for _, c := range detail.Sessions {
				section.Children = append(section.Children, ui.FormRow{Title: cmp.Or(c.Title, locales.OpenSession(cx)), Detail: s.botName(c.BotId), OnPress: func() { s.open(nativeRoute{kind: routeChat, botID: c.BotId, sessionID: c.SessionId}) }})
			}
			nodes = append(nodes, section)
		}
		if len(detail.Entries) > 0 {
			nodes = append(nodes, core.Text{Content: locales.Timeline(cx), Role: core.RoleHeader, Style: ui.TypeTitle})
			for _, e := range detail.Entries {
				nodes = append(nodes, core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
					core.Text{Content: string(e.Kind) + " · " + time.UnixMilli(e.CreatedAt).Format("Jan 2, 15:04"), Style: ui.TypeCaption, StyleFunc: ui.Colored(ui.ColorsOf(cx).Muted)}, s.markdown(cx, func() string { return e.Content }, false),
				}})
			}
		}
		return core.View{Style: core.Style{Gap: 12}, Children: nodes}
	}))
}

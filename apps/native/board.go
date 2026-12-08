package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

func taskClosed(task api.TaskSummary) bool {
	return task.Status == api.TaskStatusDone || task.Status == api.TaskStatusCancelled
}

func ownerReview(task api.TaskSummary) bool {
	return task.Status == api.TaskStatusInReview && task.ReviewerKind == api.TaskReviewerKindOwner
}

func (s *workspaceShell) board(cx *core.Scope, filter string) core.Node {
	os := cx.Env().OS()
	narrow := core.NewSignal(cx, os == core.OSIOS || os == core.OSAndroid)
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
	needsCount := func() int {
		count, _ := attentionForBot(s.store.attention.Get(), filter)
		if held := s.store.held.Get(); filter == "" && held != nil {
			count += int(held.Total)
		}
		return count
	}
	surface := func() core.Style {
		p := cx.Palette()
		return core.Style{Background: p.Surface, BorderColor: p.Border}
	}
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
	scroll := viewScroll("board-view", filterChip,
		core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Wrap: core.Wrap, Gap: 8, Padding: core.Symmetric(6, 10), BorderWidth: 1, CornerRadius: ui.RadiusCard},
			StyleFunc: surface, Children: []core.Node{
				ui.Input{Value: title.Get, OnChange: title.Set, Placeholder: locales.TaskTitle(cx), Label: locales.TaskTitle(cx), TestID: "task-title",
					Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(180)}, OnSubmit: func(v string) { title.Set(v); add() }},
				s.botPicker(cx, chosen, assignee.Set), ui.Button{Text: locales.AddTask(cx), OnPress: add, Disabled: func() bool { return action.busy.Get() || strings.TrimSpace(title.Get()) == "" || chosen() == "" }},
			}}, action.feedback(), tasks.feedback(cx), attachDialog,
		core.Show{When: func() bool { return needsCount() > 0 }, Then: func(cx *core.Scope) core.Node {
			return focalCard(cx, "board-needs-you", core.Text{Content: locales.NeedsYou(cx), Role: core.RoleHeader, Style: ui.TypeTitle, StyleFunc: ui.Colored(ui.ColorsOf(cx).Accent)}, stableRows,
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
				}))
		}}, core.Dynamic(func(cx *core.Scope) core.Node {
			var lanes [4][]api.TaskSummary
			list := tasks.value.Get()
			if list != nil {
				for _, task := range list.Tasks {
					if !matches(task.AssigneeBotId) || ownerReview(task) {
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
					lanes[lane] = append(lanes[lane], task)
				}
			}
			titles := [...]string{locales.Blocked(cx), locales.Active(cx), locales.Later(cx), locales.Completed(cx)}
			var sections []core.Node
			for i, lane := range lanes {
				if len(lane) == 0 {
					continue
				}
				title := fmt.Sprintf("%s  %d", titles[i], len(lane))
				var heading core.Node = core.Text{Content: title, Role: core.RoleHeader, Style: ui.TypeTitle}
				if i == 3 {
					expanded := completed.Get()
					icon := lucide.ChevronRight
					if expanded {
						icon = lucide.ChevronDown
					}
					heading = ui.Button{Text: title, Icon: icon, Variant: ui.ButtonGhost, Style: core.Style{AlignSelf: core.AlignStart}, OnPress: func() { completed.Set(!expanded) }}
					if !expanded {
						sections = append(sections, heading)
						continue
					}
				}
				rows := make([]core.Node, 0, len(lane))
				for j, task := range lane {
					rows = append(rows, s.boardTaskRow(cx, task, j+1 < len(lane), narrow.Get, func() { openTask(task.Key) }))
				}
				sections = append(sections, core.View{Style: core.Style{Gap: 6}, Children: []core.Node{heading,
					core.View{Style: core.Style{BorderWidth: 1, CornerRadius: ui.RadiusCard, Overflow: core.Hidden}, StyleFunc: surface, Children: rows},
				}})
			}
			if len(sections) == 0 && list != nil && s.store.attention.Get() != nil && s.store.held.Get() != nil && needsCount() == 0 {
				return core.Text{Content: locales.NoItems(cx), Style: ui.TypeCaption.Merge(core.Style{AlignSelf: core.AlignCenter}), StyleFunc: ui.Colored(ui.ColorsOf(cx).Muted)}
			}
			return core.View{Style: core.Style{Gap: 14}, Children: sections}
		}))
	scroll.OnLayout = func(b core.Bounds) { narrow.Set(b.Size.Width > 0 && b.Size.Width < 520) }
	return scroll
}

func (s *workspaceShell) boardTaskRow(cx *core.Scope, task api.TaskSummary, divider bool, narrow func() bool, open func()) core.Node {
	name := s.botName(task.AssigneeBotId)
	muted := ui.Colored(ui.ColorsOf(cx).Muted)
	children := []core.Node{
		core.View{Style: core.Style{Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 4, FlexShrink: core.NoShrink}, StyleFunc: func() core.Style {
			p := cx.Palette()
			color := p.TextMuted
			switch {
			case task.Blocked || ownerReview(task):
				color = p.Warning
			case task.Status == api.TaskStatusInProgress || task.Status == api.TaskStatusDone:
				color = p.Success
			}
			return core.Style{Background: color}
		}},
		core.Text{Content: task.Key, Style: ui.TypeCode, StyleFunc: muted},
		core.Text{Content: task.Title, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
		ui.Badge{Text: taskStatus(cx, task.Status)},
		botAvatar(task.AssigneeBotId, name, 18),
		core.Show{When: func() bool { return !narrow() }, Then: func(*core.Scope) core.Node {
			return core.Text{Content: name, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{MaxWidth: core.Pt(110), FlexShrink: core.Shrink(1)}), StyleFunc: muted}
		}},
	}
	style := core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Symmetric(10, 12)}
	if divider {
		style.Borders.Bottom = 1
	}
	return base.Button{Label: task.Key + " · " + task.Title, OnPress: func(core.PressEvent) { open() }, Style: style,
		StyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{BorderColor: p.Border, Hover: &core.Style{Background: p.SurfaceHover}, FocusVisible: ui.FocusRing(cx, -2)}
		}, Children: children}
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
				ui.Badge{Text: taskStatus(cx, t.Status)}, botAvatar(t.AssigneeBotId, s.botName(t.AssigneeBotId), 20),
				core.Text{ContentFunc: func() string { return s.botName(t.AssigneeBotId) }, Style: ui.TypeBody},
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
		return detail != nil && ownerReview(detail.Task)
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
			ui.Input{Label: locales.ReviewNote(cx), Placeholder: locales.ReviewNote(cx), TestID: "review-note", Value: note.Get, OnChange: note.Set, Multiline: true},
			actionRow(
				ui.Button{Text: locales.Approve(cx), Disabled: disabled, OnPress: func() { submit(api.TaskReviewDecisionApprove) }},
				ui.Button{Text: locales.RequestChanges(cx), Variant: ui.ButtonSecondary, Disabled: func() bool { return disabled() || strings.TrimSpace(note.Get()) == "" }, OnPress: func() { submit(api.TaskReviewDecisionRequestChanges) }},
			),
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

package main

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"uuid"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/chat"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

type chatDraft struct {
	text            *core.Signal[string]
	attachments     *core.Signal[[]api.Attachment]
	shared          *core.Signal[[]sharedFile]
	pending, answer api.MessageInput
}

type chatScreen struct {
	cx                          *core.Scope
	shell                       *workspaceShell
	route                       nativeRoute
	meta                        viewData[api.Session]
	draft                       *chatDraft
	state                       transcriptState
	tick                        *core.Signal[int]
	connected, more, sendFailed *core.Signal[bool]
	action                      viewAction
}

func (s *workspaceShell) chat(cx *core.Scope, r nativeRoute) core.Node {
	if r.botID == "" {
		return viewScroll("chat-view", core.Text{Content: locales.Loading(cx), Style: ui.TypeBody})
	}
	id := r.sessionID
	meta := watchView(cx, s, "sessions", func(ctx context.Context) (api.Session, error) {
		if id == 0 {
			main, err := s.client.GetMainSession(ctx, r.botID)
			if err != nil {
				return api.Session{}, err
			}
			id = main.Id
		}
		return s.client.GetSession(ctx, r.botID, id)
	})
	draft := s.chatDrafts[r]
	if draft == nil {
		draft = &chatDraft{text: core.NewSignal(s.scope, ""), attachments: core.NewSignalFunc[[]api.Attachment](s.scope, nil, nil), shared: core.NewSignalFunc[[]sharedFile](s.scope, nil, nil)}
		s.chatDrafts[r] = draft
	}
	c := &chatScreen{cx: cx, shell: s, route: r, meta: meta, draft: draft, tick: core.NewSignal(cx, 0), connected: core.NewSignal(cx, false), more: core.NewSignal(cx, false), sendFailed: core.NewSignal(cx, false), action: newViewAction(cx, s)}
	var streamingID int64
	var stop context.CancelFunc
	cx.Cleanup(func() {
		s.chatSessionName.Set("")
		if stop != nil {
			stop()
		}
	})
	cx.Effect(func() {
		if current := c.meta.value.Get(); current != nil && s.activeRoute() == r {
			s.chatSessionName.Set(sessionName(cx, *current))
		}
	})
	cx.Effect(func() {
		current := c.meta.value.Get()
		if current == nil || current.Id <= 0 || current.Id == streamingID {
			return
		}
		streamingID = current.Id
		if stop != nil {
			stop()
		}
		ctx, cancel := context.WithCancel(c.action.ctx)
		stop = cancel
		path := sessionPath(r.botID, current.Id)
		hydrated := false
		go s.client.followTranscript(ctx, path, func(e transcriptEvent) {
			postCurrent(ctx, cx, func() {
				if e.Type == "notifications" {
					if e.Initial {
						hydrated = true
					} else if hydrated {
						s.notices.showLiveChat(cx, s.host.target, r, c.state.notices, e.Notifications)
					}
				}
				c.state.apply(e)
				c.changed()
				if e.Type == "snapshot" {
					c.connected.Set(true)
				}
			})
		}, func() { postCurrent(ctx, cx, func() { hydrated = false; c.connected.Set(false) }) }, func() { postCurrent(ctx, cx, s.authExpired) })
	})
	conversation := chat.NewConversationState(cx)
	turns := core.NewMemoFunc(cx, func() []nativeTurn { c.tick.Get(); return projectTurns(&c.state) }, nil)
	return core.View{TestID: "chat-view", Style: ui.FillRest, Children: []core.Node{
		c.meta.feedback(cx),
		core.Show{When: func() bool { return c.meta.value.Get() != nil && !c.connected.Get() }, Then: func(*core.Scope) core.Node {
			return core.Text{Content: locales.QuickAskConnecting(cx), Style: ui.TypeCaption}
		}},
		chat.Conversation{State: conversation, JumpLabel: locales.QuickAskJump(cx), ContentWidth: chatContentWidth, OnLoadMoreAtStart: c.loadMore, Children: []core.Node{
			core.Show{When: func() bool { c.tick.Get(); return c.state.cursor != (transcriptCursor{}) }, Then: func(*core.Scope) core.Node {
				return ui.Button{Text: locales.LoadHistory(cx), OnPress: c.loadMore, Disabled: c.more.Get}
			}},
			core.Each(turns.Get, func(t nativeTurn) string { return t.key }, func(row *core.Scope, t func() nativeTurn, _ func() int) core.Node {
				return c.renderTurn(row, t, conversation)
			}),
		}},
		c.interactions(), c.composer(),
	}}
}

func (c *chatScreen) changed() { c.tick.Update(func(n int) int { return n + 1 }) }

func (c *chatScreen) loadMore() {
	current := c.meta.value.GetUntracked()
	cursor := c.state.cursor
	if current == nil || cursor == (transcriptCursor{}) || c.more.GetUntracked() {
		return
	}
	ctx := c.action.ctx
	c.more.Set(true)
	path := sessionPath(c.route.botID, current.Id)
	go func() {
		page, err := c.shell.client.history(ctx, path, cursor)
		postCurrent(ctx, c.cx, func() {
			c.more.Set(false)
			if err != nil {
				c.report(err)
				return
			}
			c.state.mergeHistory(page, cursor)
			c.changed()
		})
	}()
}

func (c *chatScreen) report(err error) {
	if err == nil {
		return
	}
	if errors.Is(err, errDexAuthRequired) {
		c.shell.authExpired()
		return
	}
	c.action.problem.Set(viewError(err))
}

func messageID(old api.MessageInput, input api.MessageInput) api.MessageInput {
	sameAnswer := old.AnswersQuestionId == nil && input.AnswersQuestionId == nil || old.AnswersQuestionId != nil && input.AnswersQuestionId != nil && *old.AnswersQuestionId == *input.AnswersQuestionId
	if old.Id != "" && sameAnswer && old.Text == input.Text && slices.Equal(attachmentIDs(old), attachmentIDs(input)) {
		input.Id = old.Id
	} else {
		input.Id = uuid.NewV7().String()
	}
	return input
}

func attachmentIDs(input api.MessageInput) []string {
	if input.Attachments != nil {
		return *input.Attachments
	}
	return nil
}

func (c *chatScreen) send() {
	current := c.meta.value.GetUntracked()
	if current == nil || current.ReadOnly || c.action.busy.GetUntracked() || !c.connected.GetUntracked() || len(c.draft.shared.GetUntracked()) > 0 {
		return
	}
	draft := c.draft.text.GetUntracked()
	text := strings.TrimSpace(draft)
	var ids []string
	for _, a := range c.draft.attachments.GetUntracked() {
		ids = append(ids, a.ID)
	}
	if text == "" && len(ids) == 0 {
		return
	}
	input := api.MessageInput{Text: text}
	if len(ids) > 0 {
		input.Attachments = &ids
	}
	input = messageID(c.draft.pending, input)
	c.draft.pending = input
	c.sendFailed.Set(false)
	c.action.run(func(ctx context.Context) error {
		return c.shell.client.SendMessage(ctx, c.route.botID, current.Id, input)
	}, func(err error) {
		if err == nil {
			if c.draft.text.GetUntracked() == draft {
				c.draft.text.Set("")
			}
			remaining := slices.DeleteFunc(slices.Clone(c.draft.attachments.GetUntracked()), func(a api.Attachment) bool { return slices.Contains(ids, a.ID) })
			c.draft.attachments.Set(remaining)
			c.draft.pending = api.MessageInput{}
		} else {
			c.sendFailed.Set(true)
		}
	})
}

func (c *chatScreen) stop() {
	current := c.meta.value.GetUntracked()
	target := c.state.runTarget
	if current == nil || target == "" || !c.connected.GetUntracked() {
		return
	}
	c.action.run(func(ctx context.Context) error {
		return c.shell.client.AbortSession(ctx, c.route.botID, current.Id, target)
	}, func(err error) {
		if _, ok := errors.AsType[*workspaceConflictError](err); ok {
			c.action.problem.Set(locales.QuickAskRunChanged(c.cx))
		}
	})
}

func (c *chatScreen) interactions() core.Node {
	type promptState struct {
		id          int64
		question    *api.SessionQuestion
		interaction *api.AcpInteraction
	}
	// Turn activity and other session updates must not replace an open card
	// while the Owner is typing or pressing an answer.
	prompts := core.NewMemoFunc(c.cx, func() promptState {
		if meta := c.meta.value.Get(); meta != nil && !meta.ReadOnly {
			return promptState{meta.Id, meta.Question, meta.AcpInteraction}
		}
		return promptState{}
	}, func(a, b promptState) bool { return reflect.DeepEqual(a, b) })
	answer := core.NewSignal(c.cx, "")
	var questionID string
	c.cx.Effect(func() {
		id := ""
		if q := prompts.Get().question; q != nil {
			id = q.Id
		}
		if questionID != id {
			questionID = id
			answer.Set("")
		}
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		meta := prompts.Get()
		if interaction := meta.interaction; interaction != nil {
			send := func(action, opt string) {
				c.action.run(func(ctx context.Context) error {
					return c.shell.client.doJSON(ctx, http.MethodPost, sessionPath(c.route.botID, meta.id)+"/acp-interaction", api.AcpInteractionAnswer{InteractionID: interaction.ID, Action: action, OptionID: opt}, nil)
				}, func(err error) {
					if err == nil {
						c.meta.refresh()
					}
				})
			}
			nodes := []core.Node{core.Text{Content: locales.ApproveTool(cx) + " · " + interaction.CLI, Style: ui.TypeTitle}, core.Text{Content: interaction.Title, Style: ui.TypeBody}}
			if interaction.Detail != "" {
				nodes = append(nodes, c.shell.markdown(cx, func() string { return interaction.Detail }, false))
			}
			var options []core.Node
			for _, opt := range interaction.Options {
				kind := opt.Kind
				switch opt.Kind {
				case "allow_once":
					kind = locales.AllowOnce(cx)
				case "allow_always":
					kind = locales.AlwaysAllow(cx)
				case "reject_once":
					kind = locales.RejectOnce(cx)
				case "reject_always":
					kind = locales.AlwaysReject(cx)
				}
				options = append(options, ui.Button{Text: kind + " · " + opt.Name, Variant: ui.ButtonSecondary, Disabled: c.action.busy.Get, OnPress: func() { send("select", opt.ID) }})
			}
			options = append(options, ui.Button{Text: locales.NavCancel(cx), Variant: ui.ButtonGhost, Disabled: c.action.busy.Get, OnPress: func() { send("cancel", "") }})
			nodes = append(nodes, actionRow(options...))
			return c.interactionCard(cx, "acp-interaction", nodes...)
		}
		q := meta.question
		if q == nil {
			return nil
		}
		header := locales.Question(cx)
		if q.Action != nil {
			switch *q.Action {
			case api.SessionQuestionActionArchive:
				header = locales.ArchiveBot(cx)
			case api.SessionQuestionActionTool:
				header = locales.ApproveTool(cx)
			}
		}
		nodes := []core.Node{core.Text{Content: locales.NeedsYou(cx) + " · " + header, Role: core.RoleHeader, Style: ui.TypeTitle}, c.shell.markdown(cx, func() string { return q.Text }, false)}
		if q.Status == api.SessionQuestionStatus("answered") {
			text := locales.AnswerQueued(cx)
			if q.Answer != nil {
				text += " · " + *q.Answer
			}
			if q.Outcome != nil {
				text += " · " + *q.Outcome
			}
			nodes = append(nodes, core.Text{Content: text, Style: ui.TypeBody})
			return c.interactionCard(cx, "question-card", nodes...)
		}
		submit := func(value string) {
			if value = strings.TrimSpace(value); value == "" || c.action.busy.GetUntracked() {
				return
			}
			input := messageID(c.draft.answer, api.MessageInput{Text: value, AnswersQuestionId: &q.Id})
			c.draft.answer = input
			c.action.run(func(ctx context.Context) error { return c.shell.client.SendMessage(ctx, c.route.botID, meta.id, input) }, func(err error) {
				if err == nil {
					answer.Set("")
					c.meta.refresh()
				}
			})
		}
		if len(q.Options) > 0 {
			options := make([]core.Node, 0, len(q.Options))
			for i, opt := range q.Options {
				options = append(options, ui.Button{Text: string(rune('A'+i)) + ". " + opt, Variant: ui.ButtonSecondary, Disabled: c.action.busy.Get, OnPress: func() { submit(opt) }})
			}
			nodes = append(nodes, actionRow(options...))
		}
		nodes = append(nodes, core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8}, Children: []core.Node{
			ui.Input{Label: locales.Answer(cx), Placeholder: locales.Answer(cx), TestID: "question-answer", Value: answer.Get, OnChange: answer.Set, OnSubmit: submit, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0)}},
			ui.Button{Text: locales.Answer(cx), OnPress: func() { submit(answer.Get()) }, Disabled: func() bool { return c.action.busy.Get() || strings.TrimSpace(answer.Get()) == "" }},
		}})
		return c.interactionCard(cx, "question-card", nodes...)
	})
}

func actionRow(nodes ...core.Node) core.Node {
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Wrap: core.Wrap, Gap: 6}, Children: nodes}
}

const chatContentWidth = 760

func chatColumn(padding core.Points, nodes ...core.Node) core.Node {
	return core.View{Style: core.Style{Width: core.Pct(100), Padding: core.Symmetric(padding, 12)}, Children: []core.Node{
		core.View{Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(chatContentWidth), AlignSelf: core.AlignCenter, Gap: 4}, Children: nodes},
	}}
}

func (c *chatScreen) interactionCard(cx *core.Scope, id string, nodes ...core.Node) core.Node {
	return core.Scroll{Style: core.Style{MaxHeight: core.Pt(280), FlexShrink: core.NoShrink}, Children: []core.Node{
		chatColumn(6, focalCard(cx, id, nodes...)),
	}}
}

func (c *chatScreen) composer() core.Node {
	cx := c.cx
	uploadBusy, model := core.NewSignal(cx, false), core.NewSignal(cx, false)
	cx.Effect(func() { c.shareEffect(uploadBusy) })
	return chatColumn(8, c.action.feedback(), c.pendingSharedFiles(uploadBusy),
		core.Show{When: model.Get, Then: func(cx *core.Scope) core.Node { return c.modelDialog(cx, model) }},
		core.Show{When: func() bool {
			meta := c.meta.value.Get()
			return meta != nil && !meta.ReadOnly && c.sendFailed.Get() &&
				strings.TrimSpace(c.draft.text.Get()) == c.draft.pending.Text &&
				slices.EqualFunc(c.draft.attachments.Get(), attachmentIDs(c.draft.pending), func(a api.Attachment, id string) bool { return a.ID == id })
		}, Then: func(cx *core.Scope) core.Node {
			return ui.Button{Text: locales.Retry(cx), Variant: ui.ButtonSecondary, OnPress: c.send,
				Disabled: func() bool {
					return !c.connected.Get() || c.action.busy.Get() || uploadBusy.Get() || len(c.draft.shared.Get()) > 0
				}}
		}},
		core.Show{When: func() bool { return c.meta.value.Get() != nil && c.meta.value.Get().ReadOnly }, Then: func(*core.Scope) core.Node {
			return core.Text{Content: locales.ReadOnlySession(cx), TestID: "read-only-session", Style: ui.TypeBody}
		}, Else: func(*core.Scope) core.Node {
			return chat.Composer{TestID: "native-composer", Draft: c.draft.text.Get, OnDraftChange: c.draft.text.Set, Label: locales.QuickAskPrompt(cx), Placeholder: locales.QuickAskPrompt(cx), SendLabel: locales.QuickAskSend(cx), StopLabel: locales.QuickAskStop(cx), OnSend: c.send, OnStop: c.stop,
				Running: func() bool { c.tick.Get(); return c.state.running }, SendDisabled: func() bool {
					return !c.connected.Get() || c.action.busy.Get() || uploadBusy.Get() || len(c.draft.shared.Get()) > 0
				},
				StopDisabled: func() bool { c.tick.Get(); return !c.connected.Get() || c.state.runTarget == "" || c.action.busy.Get() },
				Accessory: func(view *core.Scope) core.Node {
					return c.composerActions(view, uploadBusy, model)
				},
				HasAttachments: func() bool { return len(c.draft.attachments.Get()) > 0 }, Attachments: func(view *core.Scope) core.Node { return c.attachmentPills(view) },
			}
		}})
}

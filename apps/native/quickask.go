package main

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"uuid"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/chat"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/engine"
)

type quickAskWorkspace struct {
	client        *workspaceClient
	needsAuth     bool
	onAuthExpired func()
}

type quickAskDraft struct {
	target, botID string
	text          *core.Signal[string]
	pending       api.MessageInput
}

func openQuickAsk(cx *core.Scope, workspace func() quickAskWorkspace, showWindow func(), openRoute func(string)) *desktop.Window {
	return desktop.OpenPanel(cx, desktop.PanelOptions{Width: 520, Height: 480, HideOnBlur: true}, func(panelCX *core.Scope) core.Node {
		saved := quickAskDraft{text: core.NewSignal(panelCX, "")}
		w := panelCX.CurrentWindow()
		panelCX.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, w.Hide)
		panelCX.OnKeyWith("mod+w", core.KeyOptions{When: core.KeyAlways}, w.Hide)
		w.OnClosing(panelCX, func(c *core.WindowClosing) {
			c.Cancel()
			w.Hide()
		})
		openMain := func() { showWindow(); w.Hide() }
		return core.View{Style: ui.FillRest, StyleFunc: func() core.Style {
			palette := panelCX.Palette()
			background, _ := palette.Color("popover")
			return core.Style{Background: cmp.Or(background, palette.Background)}
		}, Children: []core.Node{core.Dynamic(func(*core.Scope) core.Node {
			state := workspace()
			// Watch workspace changes even while the composer is unmounted.
			var target string
			if state.client != nil {
				target = state.client.origin
			}
			if target == "" || target != saved.target {
				saved.target, saved.botID, saved.pending = target, "", api.MessageInput{}
				saved.text.Set("")
			}
			return core.Show{When: w.Visible, Then: func(view *core.Scope) core.Node {
				switch {
				case state.needsAuth:
					return quickAskNotice(view, locales.QuickAskAuthTitle, locales.QuickAskAuth, openMain)
				case state.client == nil:
					return quickAskNotice(view, locales.QuickAskOfflineTitle, locales.QuickAskOffline, openMain)
				default:
					return quickAskChat(view, panelCX, state, &saved, openMain, openRoute)
				}
			}}
		})}}
	})
}

func quickAskNotice(cx *core.Scope, title, detail func(*core.Scope) string, openMain func()) core.Node {
	return core.View{Style: ui.FillRest, Children: []core.Node{
		quickAskHeader(cx, nil, nil),
		core.View{Style: quickAskCenter, Children: []core.Node{
			quickAskIntro(cx, title, detail),
			ui.Button{Text: locales.QuickAskMainWindow(cx), OnPress: openMain},
		}},
	}}
}

var quickAskCenter = core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Padding: core.All(24), Gap: 16}

func quickAskIntro(cx *core.Scope, title, detail func(*core.Scope) string) core.Node {
	muted := ui.Colored(ui.ColorsOf(cx).Muted)
	return core.View{Style: core.Style{AlignItems: core.AlignCenter, Gap: 6, MaxWidth: core.Pt(340)}, Children: []core.Node{
		core.Text{Content: title(cx), Role: core.RoleHeader, Style: core.Style{FontSize: 18, FontWeight: ui.Semibold, TextAlign: core.TextAlignCenter}},
		core.Text{Content: detail(cx), Style: core.Style{FontSize: 13, TextAlign: core.TextAlignCenter}, StyleFunc: muted},
	}}
}

func quickAskLine(cx *core.Scope) core.Node {
	return core.View{Style: core.Style{Height: core.Pt(0.5), FlexShrink: core.NoShrink}, StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Border} }}
}

func quickAskHeader(cx *core.Scope, bot, open core.Node) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{StyleFunc: func() core.Style { return core.Style{Background: colors.Surface()} }, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Padding: core.Symmetric(8, 16), Gap: 8}, Children: []core.Node{
			ui.Icon(lucide.Zap, 16, colors.Accent),
			core.Text{Content: locales.QuickAskTitle(cx), Role: core.RoleHeader, Style: core.Style{FontSize: 14, FontWeight: ui.Semibold}},
			bot,
			core.View{Style: core.Style{FlexGrow: 1}},
			open,
		}},
		quickAskLine(cx),
	}}
}

type quickAskConnection uint8

const (
	quickAskConnecting quickAskConnection = iota
	quickAskReady
	quickAskDisconnected
	quickAskAuth
)

type quickAskBot struct{ ID, Name string }

type quickAskTranscript struct {
	items     []engine.Item
	running   bool
	runTarget string
}

func quickAskChat(cx, panelCX *core.Scope, workspace quickAskWorkspace, saved *quickAskDraft, openMain func(), openRoute func(string)) core.Node {
	service := workspace.client
	lifetime := cx.Context()
	bots := core.NewSignalFunc[[]quickAskBot](cx, nil, nil)
	selected := core.NewSignal(cx, quickAskBot{})
	connection := core.NewSignal(cx, quickAskConnecting)
	transcript := core.NewSignalFunc(cx, quickAskTranscript{}, nil)
	draft := saved.text
	writing := core.NewSignal(cx, false)
	feedback := core.NewSignal(cx, "")
	var generation uint64
	var requestCtx context.Context
	var cancel context.CancelFunc
	var sessionID int64

	post := func(ctx context.Context, gen uint64, apply func()) {
		cx.Post(func() {
			if ctx.Err() == nil && gen == generation {
				apply()
			}
		})
	}
	problem := func(err error) {
		if errors.Is(err, errDexAuthRequired) {
			connection.Set(quickAskAuth)
			cancel()
			if workspace.onAuthExpired != nil {
				workspace.onAuthExpired()
			}
			return
		}
		connection.Set(quickAskDisconnected)
	}
	selectBot := func(bot quickAskBot) {
		if saved.botID != "" && saved.botID != bot.ID {
			draft.Set("")
			saved.pending = api.MessageInput{}
		}
		saved.botID = bot.ID
		selected.Set(bot)
	}
	start := func(bot quickAskBot) {
		if cancel != nil {
			cancel()
		}
		if bot.ID != "" && bot != selected.GetUntracked() {
			selectBot(bot)
			transcript.Set(quickAskTranscript{})
		}
		preferredBot := saved.botID
		generation++
		gen := generation
		ctx, stop := context.WithCancel(lifetime)
		requestCtx, cancel = ctx, stop
		connection.Set(quickAskConnecting)
		writing.Set(false)
		feedback.Set("")
		go func() {
			if bot.ID == "" {
				entries, err := service.ListBots(ctx)
				if err != nil {
					post(ctx, gen, func() { problem(err) })
					return
				}
				var list []quickAskBot
				for _, entry := range entries {
					if notificationSegment(entry.ID) {
						list = append(list, quickAskBot{ID: entry.ID, Name: cmp.Or(entry.Name, entry.ID)})
					}
				}
				if len(list) == 0 {
					post(ctx, gen, func() { connection.Set(quickAskDisconnected) })
					return
				}
				index := slices.IndexFunc(list, func(b quickAskBot) bool { return b.ID == preferredBot })
				if index < 0 {
					index = max(0, slices.IndexFunc(list, func(b quickAskBot) bool { return b.ID == "default" }))
				}
				bot = list[index]
				choice := bot
				post(ctx, gen, func() { bots.Set(list); selectBot(choice) })
			}
			session, err := service.GetMainSession(ctx, bot.ID)
			if err != nil {
				post(ctx, gen, func() { problem(err) })
				return
			}
			if session.Id <= 0 {
				post(ctx, gen, func() { connection.Set(quickAskDisconnected) })
				return
			}
			streamCtx, stopStream := context.WithCancel(ctx)
			defer stopStream()
			seenSnapshot := false
			err = service.streamSession(streamCtx, sessionPath(bot.ID, session.Id)+"/events", func(kind string, raw []byte) {
				var e engine.Event
				if json.Unmarshal(raw, &e) != nil {
					stopStream()
					return
				}
				e.Type = cmp.Or(kind, e.Type)
				seenSnapshot = seenSnapshot || e.Type == "snapshot"
				if !seenSnapshot {
					stopStream()
					return
				}
				post(ctx, gen, func() {
					switch e.Type {
					case "snapshot":
						sessionID = session.Id
						transcript.Set(quickAskTranscript{items: e.Items, running: e.Running, runTarget: e.RunTarget})
						connection.Set(quickAskReady)
					case "run", "item", "append":
						s := transcript.GetUntracked()
						s.apply(e)
						transcript.Set(s)
					}
				})
			})
			post(ctx, gen, func() { problem(err) })
		}()
	}
	start(quickAskBot{})

	ready := func() bool { return connection.Get() == quickAskReady }
	canStop := func() bool {
		s := transcript.Get()
		return ready() && s.running && s.runTarget != "" && !writing.Get()
	}
	write := func(input *api.MessageInput, runTarget string) {
		ctx, gen, id := requestCtx, generation, sessionID
		target, botID, sentDraft := saved.target, saved.botID, draft.GetUntracked()
		writing.Set(true)
		feedback.Set("")
		go func() {
			var err error
			if input != nil {
				err = service.SendMessage(ctx, botID, id, *input)
			} else {
				err = service.AbortSession(ctx, botID, id, runTarget)
			}
			_, conflict := errors.AsType[*workspaceConflictError](err)
			if input != nil && err == nil {
				// The panel keeps the draft after the send's chat scope closes.
				panelCX.Post(func() {
					if saved.target != target || saved.botID != botID || saved.pending.Id != input.Id {
						return
					}
					saved.pending = api.MessageInput{}
					if draft.GetUntracked() == sentDraft {
						draft.Set("")
					}
				})
			}
			post(ctx, gen, func() {
				writing.Set(false)
				switch {
				case errors.Is(err, errDexAuthRequired):
					problem(err)
				case input != nil && err != nil:
					feedback.Set(locales.QuickAskSendFailed(cx))
				case conflict:
					feedback.Set(locales.QuickAskRunChanged(cx))
				case err != nil:
					feedback.Set(locales.QuickAskStopFailed(cx))
				}
			})
		}()
	}
	send := func() {
		text := strings.TrimSpace(draft.GetUntracked())
		if text == "" || !core.Untracked(cx, ready) || writing.GetUntracked() {
			return
		}
		input := saved.pending
		if input.Id == "" || input.Text != text {
			input = api.MessageInput{Id: uuid.NewV7().String(), Text: text}
		}
		saved.pending = input
		write(&input, "")
	}
	stop := func() {
		if core.Untracked(cx, canStop) {
			write(nil, transcript.GetUntracked().runTarget)
		}
	}

	return core.Show{When: func() bool { return connection.Get() == quickAskAuth }, Then: func(view *core.Scope) core.Node {
		return quickAskNotice(view, locales.QuickAskAuthTitle, locales.QuickAskAuth, openMain)
	}, Else: func(view *core.Scope) core.Node {
		cycle := func() {
			list := bots.GetUntracked()
			if len(list) > 1 {
				start(list[(slices.Index(list, selected.GetUntracked())+1)%len(list)])
			}
		}
		botName := func() string { return selected.Get().Name }
		buttonStyle := core.Style{Height: core.Pt(28)}
		bot := core.Show{When: func() bool { return len(bots.Get()) > 1 }, Then: func(*core.Scope) core.Node {
			return ui.Button{TextFunc: func() string {
				name := []rune(botName())
				if len(name) > 16 {
					return string(name[:16]) + "…"
				}
				return string(name)
			}, LabelFunc: botName, Icon: lucide.ChevronsUpDown, Variant: ui.ButtonGhost, Style: buttonStyle, OnPress: cycle}
		}, Else: func(*core.Scope) core.Node {
			return core.Text{ContentFunc: botName, MaxLines: 1, Style: core.Style{MaxWidth: core.Pt(232), FontSize: 12, FontWeight: ui.Medium}, StyleFunc: ui.Colored(ui.ColorsOf(view).Muted)}
		}}
		open := ui.Button{Text: locales.QuickAskOpenDex(view), Variant: ui.ButtonGhost, Style: buttonStyle,
			Disabled: func() bool { return selected.Get().ID == "" }, OnPress: func() {
				openMain()
				openRoute("/b/" + selected.GetUntracked().ID)
			}}
		return core.View{Style: ui.FillRest, Children: []core.Node{
			quickAskHeader(view, bot, open),
			quickAskConversation(view, transcript.Get, connection.Get),
			quickAskLine(view),
			core.View{Style: core.Style{Padding: core.Symmetric(10, 16), Gap: 6}, StyleFunc: func() core.Style { return core.Style{Background: view.Palette().Surface} }, Children: []core.Node{
				core.Show{When: func() bool { return connection.Get() == quickAskDisconnected }, Then: func(view *core.Scope) core.Node {
					return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 8}, Children: []core.Node{
						ui.Textf(func() string { return locales.QuickAskDisconnected(view) }, 12, ui.Medium, ui.ColorsOf(view).Muted),
						ui.Button{Text: locales.QuickAskReconnect(view), Variant: ui.ButtonSecondary, Style: buttonStyle, OnPress: func() { start(selected.GetUntracked()) }},
					}}
				}},
				core.Show{When: func() bool { return feedback.Get() != "" }, Then: func(view *core.Scope) core.Node {
					return ui.Textf(feedback.Get, 12, ui.Medium, ui.ColorsOf(view).Danger)
				}},
				chat.Composer{Draft: draft.Get, OnDraftChange: draft.Set, AutoFocus: true,
					Label: locales.QuickAskPrompt(view), Placeholder: locales.QuickAskPrompt(view),
					SendLabel: locales.QuickAskSend(view), StopLabel: locales.QuickAskStop(view),
					Running:      func() bool { return transcript.Get().running },
					SendDisabled: func() bool { return !ready() || writing.Get() },
					StopDisabled: func() bool { return !canStop() }, OnSend: send, OnStop: stop,
				},
			}},
		}}
	}}
}

func (s *quickAskTranscript) apply(e engine.Event) {
	switch e.Type {
	case "run":
		s.running, s.runTarget = e.Running, e.RunTarget
	case "item":
		if e.Item == nil || e.Item.ID == "" {
			return
		}
		at := slices.IndexFunc(s.items, func(item engine.Item) bool { return item.ID == e.Item.ID })
		if at >= 0 {
			s.items[at] = *e.Item
		} else {
			s.items = append(s.items, *e.Item)
		}
		// Live output goes before the queued prompts in the transcript.
		if !e.Item.Queued {
			queued := slices.IndexFunc(s.items, func(item engine.Item) bool { return item.Queued })
			if at < 0 {
				at = len(s.items) - 1
			}
			if queued >= 0 && at > queued {
				copy(s.items[queued+1:at+1], s.items[queued:at])
				s.items[queued] = *e.Item
			}
		}
	case "append":
		if at := slices.IndexFunc(s.items, func(item engine.Item) bool { return item.ID == e.ID }); at >= 0 {
			s.items[at].Text += e.Text
		}
	}
}

type quickAskTurn struct {
	id, prompt string
	steps      []engine.Item
	final      string
	status     chat.Status
}

func (s quickAskTranscript) turns() []quickAskTurn {
	var turns []quickAskTurn
	var current quickAskTurn
	var answer engine.Item
	addText := func(item engine.Item) {
		if item.Text != "" {
			current.steps = append(current.steps, item)
		}
	}
	finish := func() {
		if current.id != "" {
			current.final = answer.Text
			turns = append(turns, current)
		}
		current, answer = quickAskTurn{status: chat.Completed}, engine.Item{}
	}
	finish()
	lastActive := -1
	for _, item := range s.items {
		switch item.Kind {
		case "boundary":
			finish()
			lastActive = -1
		case "user", "session_result", "wake", "task_wake":
			finish()
			current.id, current.prompt = item.ID, cmp.Or(item.Text, item.Title)
			if item.Queued {
				current.status = chat.Waiting
			} else {
				lastActive = len(turns)
			}
		case "assistant", "tool", "error":
			if current.id == "" {
				current.id = item.ID
				lastActive = len(turns)
			}
			addText(answer)
			answer = engine.Item{}
			switch item.Kind {
			case "assistant":
				answer = item
			case "error":
				current.status = chat.Failed
				if item.Aborted {
					current.status = chat.Cancelled
				}
				item.Text = cmp.Or(item.Text, item.Reason, item.Failure)
				addText(item)
			case "tool":
				current.steps = append(current.steps, item)
			}
		}
	}
	finish()
	if s.running && lastActive >= 0 {
		turns[lastActive].status = chat.Running
	}
	return turns[max(0, len(turns)-12):]
}

func quickAskText(text func() string) core.Text {
	return core.Text{ContentFunc: text, Style: core.Style{FontSize: 13, LineHeight: 19}}
}

func quickAskSteps(turn func() quickAskTurn, state *chat.ConversationState) []chat.Step {
	items := turn().steps
	steps := make([]chat.Step, 0, len(items))
	for _, item := range items {
		current := func() engine.Item {
			items := turn().steps
			if i := slices.IndexFunc(items, func(other engine.Item) bool { return other.ID == item.ID }); i >= 0 {
				return items[i]
			}
			return item
		}
		steps = append(steps, chat.Step{ID: item.ID, Message: func(cx *core.Scope) core.Node {
			if item.Kind != "tool" {
				return quickAskText(func() string { return current().Text })
			}
			return chat.ActivityRow{Conversation: state, Activity: func() chat.Activity {
				item := current()
				status := chat.Completed
				switch item.Status {
				case "running":
					status = chat.Running
				case "error":
					status = chat.Failed
				}
				return chat.Activity{ID: item.ID, Action: cmp.Or(item.Name, locales.QuickAskTool(cx)), Status: status}
			}}
		}})
	}
	return steps
}

func quickAskConversation(cx *core.Scope, transcript func() quickAskTranscript, connection func() quickAskConnection) core.Node {
	state := chat.NewConversationState(cx)
	turns := core.NewMemoFunc(cx, func() []quickAskTurn { return transcript().turns() }, nil)
	return core.Show{When: func() bool { return len(turns.Get()) > 0 }, Then: func(*core.Scope) core.Node {
		return chat.Conversation{State: state, JumpLabel: locales.QuickAskJump(cx), Children: []core.Node{
			core.Each(turns.Get, func(t quickAskTurn) string { return t.id }, func(_ *core.Scope, turn func() quickAskTurn, _ func() int) core.Node {
				var prompt chat.View
				if turn().prompt != "" {
					prompt = func(*core.Scope) core.Node {
						return quickAskText(func() string { return turn().prompt })
					}
				}
				return chat.Turn{Conversation: state, Prompt: prompt,
					Status:   func() chat.Status { return turn().status },
					Summary:  func() string { return locales.QuickAskSteps(cx) },
					Working:  func() string { return locales.QuickAskWorking(cx) },
					Steps:    func() []chat.Step { return quickAskSteps(turn, state) },
					HasFinal: func() bool { return turn().final != "" },
					Final: func(*core.Scope) core.Node {
						return quickAskText(func() string { return turn().final })
					},
				}
			}),
		}}
	}, Else: func(*core.Scope) core.Node {
		return core.View{Style: quickAskCenter, Children: []core.Node{
			core.Dynamic(func(view *core.Scope) core.Node {
				switch connection() {
				case quickAskReady:
					return quickAskIntro(view, locales.QuickAskEmptyTitle, locales.QuickAskEmpty)
				case quickAskDisconnected:
					return quickAskIntro(view, locales.QuickAskDisconnected, locales.QuickAskReconnectDetail)
				case quickAskConnecting:
					return core.Text{Content: locales.QuickAskConnecting(view), Style: ui.TypeBody, StyleFunc: ui.Colored(ui.ColorsOf(view).Muted)}
				case quickAskAuth:
				}
				return nil
			}),
		}}
	}}
}

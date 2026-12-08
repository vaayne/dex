package main

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/chat"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/engine"
)

type nativeTurn struct {
	key             string
	at              int64
	prompt, final   engine.Item
	steps, thoughts []engine.Item
	notice          *api.TimelineNotification
	status          chat.Status
}

func projectTurns(s *transcriptState) []nativeTurn {
	var turns []nativeTurn
	var t nativeTurn
	lastActive := -1
	finish := func() {
		if t.key != "" {
			if t.status != chat.Waiting {
				lastActive = len(turns)
			}
			turns = append(turns, t)
		}
		t = nativeTurn{status: chat.Completed}
	}
	finish()
	for _, item := range s.items() {
		if isTranscriptPrompt(item.Kind) {
			finish()
			if item.Kind == "boundary" {
				lastActive = -1
			}
			t.key, t.at, t.prompt = "item:"+item.ID, item.At, item
			if item.Queued {
				t.status = chat.Waiting
			}
			continue
		}
		if t.key == "" {
			t.key, t.at = "item:"+item.ID, item.At
		}
		switch item.Kind {
		case "thinking":
			t.thoughts = append(t.thoughts, item)
		case "assistant":
			if t.final.ID != "" {
				t.steps = append(t.steps, t.final)
			}
			t.final = item
		default:
			if t.final.ID != "" {
				t.steps = append(t.steps, t.final)
				t.final = engine.Item{}
			}
			t.steps = append(t.steps, item)
			if item.Kind == "error" {
				t.status = chat.Failed
				if item.Aborted {
					t.status = chat.Cancelled
				}
			}
		}
	}
	finish()
	if s.running && lastActive >= 0 {
		turns[lastActive].status = chat.Running
	}
	// Notifications have a separate cursor, and can arrive between two turns.
	if len(s.notices) == 0 {
		return turns
	}
	out := make([]nativeTurn, 0, len(turns)+len(s.notices))
	next := 0
	insert := func(n api.TimelineNotification) {
		out = append(out, nativeTurn{key: "notice:" + n.Id, at: n.At, notice: &n})
	}
	for _, t := range turns {
		for next < len(s.notices) && t.at > 0 && s.notices[next].At < t.at {
			insert(s.notices[next])
			next++
		}
		out = append(out, t)
	}
	for _, n := range s.notices[next:] {
		insert(n)
	}
	return out
}

func (c *chatScreen) renderTurn(cx *core.Scope, t func() nativeTurn, state *chat.ConversationState) core.Node {
	if t().notice != nil {
		return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
			core.Text{Content: locales.TimelineNotice(cx), Style: ui.TypeCaption, StyleFunc: ui.Colored(ui.ColorsOf(cx).Muted)},
			c.shell.markdown(cx, func() string { return t().notice.Text }, false),
		}}
	}
	var prompt chat.View
	if t().prompt.ID != "" {
		prompt = func(cx *core.Scope) core.Node {
			return core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
				c.shell.markdown(cx, func() string { return cmp.Or(t().prompt.Text, t().prompt.Title, t().prompt.Boundary) }, false),
				core.Each(func() []engine.Attachment { return t().prompt.Attachments }, func(a api.Attachment) string { return a.ID }, func(row *core.Scope, a func() api.Attachment, _ func() int) core.Node {
					return core.Text{ContentFunc: func() string { return a().Name }, Style: ui.TypeCaption, StyleFunc: ui.Colored(ui.ColorsOf(row).Muted)}
				}), c.childCard(cx, func() engine.Item { return t().prompt }),
			}}
		}
	}
	reasoning := func(cx *core.Scope) core.Node {
		return core.Each(func() []engine.Item { return t().thoughts }, func(i engine.Item) string { return i.ID }, func(row *core.Scope, item func() engine.Item, at func() int) core.Node {
			started := time.Now()
			if item().At > 0 {
				started = time.UnixMilli(item().At)
			}
			return chat.Reasoning{Conversation: state, Text: func() string { return item().Text }, Status: func() chat.Status {
				turn := t()
				if turn.status == chat.Running && at() == len(turn.thoughts)-1 && len(turn.steps) == 0 && turn.final.ID == "" {
					return chat.Running
				}
				return chat.Completed
			}, Elapsed: func() time.Duration { return time.Since(started) }, Content: func(view *core.Scope) core.Node { return c.itemContent(view, item) }}
		})
	}
	return chat.Turn{Conversation: state, Prompt: prompt, Reasoning: reasoning, Status: func() chat.Status { return t().status },
		Summary: func() string { return locales.QuickAskSteps(cx) }, Working: func() string { return locales.QuickAskWorking(cx) },
		HasFinal: func() bool { return t().final.ID != "" }, Final: func(view *core.Scope) core.Node {
			return c.shell.markdown(view, func() string { return t().final.Text }, true)
		},
		Steps: func() []chat.Step {
			items := t().steps
			steps := make([]chat.Step, 0, len(items))
			for _, item := range items {
				read := func() engine.Item {
					current := t().steps
					if idx := slices.IndexFunc(current, func(i engine.Item) bool { return i.ID == item.ID }); idx >= 0 {
						return current[idx]
					}
					return item
				}
				steps = append(steps, chat.Step{ID: item.ID, Message: func(view *core.Scope) core.Node {
					if item.Kind != "tool" {
						return c.shell.markdown(view, func() string { i := read(); return cmp.Or(i.Text, i.Failure, i.Reason, i.Title) }, true)
					}
					return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
						chat.ActivityRow{Conversation: state, Activity: func() chat.Activity {
							i := read()
							status := chat.Completed
							if i.Status == "error" {
								status = chat.Failed
							} else if i.Status == "running" {
								status = chat.Running
							}
							return chat.Activity{ID: i.ID, Action: cmp.Or(i.Name, locales.QuickAskTool(view)), Status: status, Mono: true, Content: func(open *core.Scope) core.Node { return c.itemContent(open, read) }}
						}}, c.childCard(view, read),
					}}
				}})
			}
			return steps
		},
	}
}

func (c *chatScreen) childCard(cx *core.Scope, item func() engine.Item) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		c.tick.Get()
		entry := item()
		id, bot := entry.ChildSessionID, c.route.botID
		if entry.Kind == "tool" && entry.Status == "done" && slices.Contains([]string{"session_new", "session_fork", "session_send"}, entry.Name) {
			var ref struct {
				ID  string `json:"id"`
				Bot string `json:"botId"`
			}
			if json.Unmarshal([]byte(entry.Output), &ref) == nil {
				id, _ = strconv.ParseInt(ref.ID, 10, 64)
				bot = cmp.Or(ref.Bot, bot)
			}
		}
		if id <= 0 {
			return nil
		}
		online := c.state.children[id]
		bot = cmp.Or(online.botID, bot)
		if !notificationSegment(bot) {
			return nil
		}
		status := online.state
		switch status {
		case "running":
			status = locales.QuickAskWorking(cx)
		case "waiting":
			status = locales.Waiting(cx)
		case "idle":
			status = locales.Idle(cx)
		}
		return ui.FormRow{Title: cmp.Or(entry.Title, locales.SessionNumber(cx, strconv.FormatInt(id, 10))), Detail: status, OnPress: func() { c.shell.open(nativeRoute{kind: routeChat, botID: bot, sessionID: id}) }}
	})
}

func (c *chatScreen) itemContent(cx *core.Scope, item func() engine.Item) core.Node {
	return core.Dynamic(func(view *core.Scope) core.Node {
		i := item()
		if !i.Truncated || i.EntryID <= 0 {
			return c.itemBody(view, i.Kind, item)
		}
		session := c.meta.value.GetUntracked()
		if session == nil {
			return nil
		}
		path := sessionPath(c.route.botID, session.Id) + "/items/" + url.PathEscape(i.ID) + "?entry=" + strconv.FormatInt(i.EntryID, 10)
		data := watchView(view, c.shell, "", func(ctx context.Context) (engine.Item, error) {
			return loadJSON[engine.Item](ctx, c.shell.client, path)
		})
		return core.View{Style: core.Style{Gap: 6}, Children: []core.Node{data.feedback(view), c.itemBody(view, i.Kind, func() engine.Item {
			if full := data.value.Get(); full != nil {
				return *full
			}
			return item()
		})}}
	})
}

func (c *chatScreen) itemBody(cx *core.Scope, kind string, item func() engine.Item) core.Node {
	if kind == "thinking" {
		return c.shell.markdown(cx, func() string { return item().Text }, true)
	}
	return core.Text{ContentFunc: func() string {
		i := item()
		var text []string
		if len(i.Args) != 0 {
			if raw, err := json.Marshal(i.Args, json.Deterministic(true)); err == nil {
				text = append(text, locales.ToolArguments(cx)+"\n"+string(raw))
			}
		}
		if i.Output != "" {
			text = append(text, locales.ToolOutput(cx)+"\n"+i.Output)
		}
		return strings.Join(text, "\n\n")
	}, Style: ui.TypeBody.Merge(core.Style{FontFamily: ui.Mono})}
}

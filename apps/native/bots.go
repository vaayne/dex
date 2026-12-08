package main

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

func (s *workspaceShell) botName(id string) string {
	for _, b := range s.store.bots.Get() {
		if b.ID == id {
			return cmp.Or(b.Name, b.ID)
		}
	}
	return id
}

func (s *workspaceShell) botPicker(cx *core.Scope, value func() string, change func(string)) core.Node {
	return ui.Select[string]{Placeholder: locales.ChooseBot(cx), Value: value, OnChange: change, OptionsFunc: func() []ui.Option[string] {
		var options []ui.Option[string]
		for _, bot := range s.store.bots.Get() {
			options = append(options, ui.Option[string]{Value: bot.ID, Label: cmp.Or(bot.Name, bot.ID)})
		}
		return options
	}}
}

func (s *workspaceShell) createBotButton(cx *core.Scope) ui.Button {
	return ui.Button{Icon: lucide.Plus, Label: locales.CreateBot(cx), TestID: "create-bot", Variant: ui.ButtonGhost, OnPress: func() { s.createBot.Set(true) }}
}

func (s *workspaceShell) bots(cx *core.Scope) core.Node {
	return viewScroll("bots-view", ui.FormSection{Children: []core.Node{core.Each(s.store.bots.Get, func(b api.Bot) string { return b.ID }, func(row *core.Scope, bot func() api.Bot, _ func() int) core.Node {
		name := func() string { b := bot(); return cmp.Or(b.Name, b.ID) }
		return ui.FormRow{TitleFunc: name, Leading: ui.Avatar{Name: name(), Size: 32}, OnPress: func() { s.open(nativeRoute{kind: routeChat, botID: bot().ID}) },
			Control: core.Dynamic(func(*core.Scope) core.Node {
				switch s.store.botStatus(bot()) {
				case "needs":
					return ui.Badge{Text: locales.NeedsAttention(row), Variant: ui.BadgeAccent}
				case "working":
					return ui.Badge{Text: locales.QuickAskWorking(row), Variant: ui.BadgeWarn}
				default:
					return nil
				}
			}),
		}
	})}})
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

func (s *workspaceShell) sessions(cx *core.Scope, botID string) core.Node {
	sessions := watchView(cx, s, "sessions", func(ctx context.Context) ([]api.Session, error) {
		main, err := s.client.GetMainSession(ctx, botID)
		if err != nil {
			return nil, err
		}
		list, err := loadJSON[api.SessionList](ctx, s.client, botPath(botID)+"/sessions")
		if err != nil {
			return nil, err
		}
		all := []api.Session{main}
		for _, session := range list.Sessions {
			if session.Id != main.Id {
				all = append(all, session)
			}
		}
		return all, nil
	})
	action := newViewAction(cx, s)
	pending := make(map[string]string)
	forkEntries := make(map[string]int64)
	run := func(op string, session api.Session) {
		id := session.Id
		targetBot := botID
		if session.BotId != nil {
			targetBot = *session.BotId
		}
		path := sessionPath(targetBot, id)
		key := path + "/" + op
		requestID := pending[key]
		if requestID == "" {
			requestID = uuid.NewV7().String()
			pending[key] = requestID
		}
		var fork api.Session
		entry := forkEntries[key]
		noHistory := locales.NoForkHistory(cx)
		action.run(func(ctx context.Context) error {
			switch op {
			case "archive":
				return s.client.doJSON(ctx, http.MethodPut, path+"/archive", nil, nil)
			case "unarchive":
				return s.client.doJSON(ctx, http.MethodDelete, path+"/archive", nil, nil)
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
				if fork.Id > 0 {
					s.open(nativeRoute{kind: routeChat, botID: targetBot, sessionID: fork.Id})
				}
			}
		})
	}
	rows := core.Each(func() []api.Session {
		if list := sessions.value.Get(); list != nil {
			return *list
		}
		return nil
	}, func(c api.Session) int64 { return c.Id }, func(row *core.Scope, read func() api.Session, _ func() int) core.Node {
		open := func() {
			c := read()
			r := nativeRoute{kind: routeChat, botID: botID}
			if !c.Main {
				r.sessionID = c.Id
			}
			if c.BotId != nil {
				r.botID = *c.BotId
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
			nodes := []core.Node{item(locales.ForkSession(row), "fork", false), item(locales.CompactSession(row), "compact", c.ReadOnly || c.Busy)}
			switch {
			case c.Main:
				nodes = append(nodes, item(locales.ClearMain(row), "clear", c.Busy))
			case c.ArchivedAt != nil:
				nodes = append(nodes, item(locales.UnarchiveSession(row), "unarchive", false))
			default:
				nodes = append(nodes, item(locales.ArchiveSession(row), "archive", c.Busy))
			}
			return core.View{Children: nodes}
		})}}
		return ui.FormRow{TitleFunc: func() string { return sessionName(row, read()) }, DetailFunc: func() string {
			c := read()
			status := sessionActivity(row, c)
			if c.UpdatedAt > 0 {
				status += " · " + time.UnixMilli(c.UpdatedAt).Format("Jan 2, 15:04")
			}
			return status
		}, OnPress: open, Control: menu}
	})
	return viewScroll("sessions-view", action.feedback(), sessions.feedback(cx), ui.FormSection{Children: []core.Node{rows}})
}

func sessionName(cx *core.Scope, c api.Session) string {
	if c.Main {
		return locales.MainChat(cx)
	}
	return cmp.Or(c.Title, locales.Sessions(cx))
}

func sessionActivity(cx *core.Scope, c api.Session) string {
	if c.ArchivedAt != nil {
		return locales.Archived(cx)
	}
	if !c.Busy {
		return locales.Idle(cx)
	}
	if c.ToolStartedAt != nil && time.Since(time.UnixMilli(*c.ToolStartedAt)) > 30*time.Minute ||
		c.ToolStartedAt == nil && c.LastActivityAt != nil && time.Since(time.UnixMilli(*c.LastActivityAt)) > 5*time.Minute {
		return locales.Stalled(cx)
	}
	return locales.QuickAskWorking(cx)
}

func (s *workspaceShell) latestForkEntry(ctx context.Context, path string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, workspaceRequestTimeout)
	defer cancel()
	var latest int64
	received := false
	err := s.client.readTranscript(ctx, path, func(e transcriptEvent) {
		if e.Type != "snapshot" {
			return
		}
		received = true
		for _, item := range e.Items {
			latest = max(latest, item.EntryID)
		}
		cancel()
	})
	if received {
		return latest, nil
	}
	return 0, err
}

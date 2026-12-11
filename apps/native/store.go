package main

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

// workspaceStore keeps only the data that the shell and OS surfaces need.
// The workspace scope owns the signals and topic listeners.
type workspaceStore struct {
	bots      *core.Signal[[]api.Bot]
	attention *core.Signal[*api.BoardAttention]
	held      *core.Signal[*api.ListHeldEvents200JSONResponse]
	connected *core.Signal[bool]
	now       func() int64
	listeners map[string]map[*topicListener]struct{}
}

type topicListener struct{ refresh func() }

func (s *workspaceStore) listen(cx *core.Scope, topic string, refresh func()) {
	listener := &topicListener{refresh: refresh}
	listeners := s.listeners[topic]
	if listeners == nil {
		listeners = make(map[*topicListener]struct{})
		s.listeners[topic] = listeners
	}
	listeners[listener] = struct{}{}
	cx.Cleanup(func() { delete(listeners, listener) })
}

func startWorkspaceStore(cx *core.Scope, client *workspaceClient, host *workspaceHost, notices *nativeNotifications, onAuthExpired func()) *workspaceStore {
	ctx, cancel := context.WithCancel(cx.Context())
	s := &workspaceStore{
		bots:      core.NewSignalFunc[[]api.Bot](cx, nil, nil),
		attention: core.NewSignal[*api.BoardAttention](cx, nil),
		held:      core.NewSignal[*api.ListHeldEvents200JSONResponse](cx, nil),
		connected: core.NewSignal(cx, false),
		listeners: make(map[string]map[*topicListener]struct{}),
	}
	now := core.NewSignal(cx, time.Now().UnixMilli())
	s.now = now.Get
	post := func(apply func()) {
		cx.Post(func() {
			if ctx.Err() == nil {
				apply()
			}
		})
	}
	expire := func() { post(onAuthExpired) }
	refreshBots := workspaceFeed(ctx, post, client.ListBots, s.bots.Set, expire)
	refreshAttention := workspaceFeed(ctx, post, client.GetBoardAttention, s.attention.Set, expire)
	refreshHeld := workspaceFeed(ctx, post, client.ListHeldEvents, s.held.Set, expire)
	var tick func()
	tick = func() {
		now.Set(time.Now().UnixMilli())
		if attention := s.attention.GetUntracked(); s.connected.GetUntracked() && attention != nil && slices.ContainsFunc(attention.Sessions, func(session api.BoardAttentionSession) bool {
			return session.State == api.BoardAttentionSessionStateRunning
		}) {
			refreshAttention()
			s.invalidate("sessions")
		}
		cx.AfterFunc(15*time.Second, tick)
	}
	cx.AfterFunc(15*time.Second, tick)
	board := func() { refreshAttention(); refreshHeld() }
	go client.streamChanges(ctx, func() {
		refreshBots()
		board()
		post(func() {
			s.connected.Set(true)
			// A reconnect can miss changes while the stream is down.
			for topic := range s.listeners {
				s.invalidate(topic)
			}
		})
	}, func(topics []string) {
		for _, topic := range topics {
			switch topic {
			case "bots":
				refreshBots()
			case "board":
				board()
			}
		}
		post(func() {
			for _, topic := range topics {
				s.invalidate(topic)
			}
		})
	}, expire, func() { post(func() { s.connected.Set(false) }) })

	var seenQuestions map[string]bool
	var lastStatus *workspaceStatus
	cx.Effect(func() {
		attention, held := s.attention.Get(), s.held.Get()
		if attention == nil {
			return
		}
		next := workspaceStatusOf(attention, held)
		if lastStatus == nil || *lastStatus != next {
			host.setBadge(cx, notices, next.Attention)
			host.status.update(host.target, next)
			lastStatus = &next
		}
		seed := seenQuestions == nil
		if seed {
			seenQuestions = make(map[string]bool)
		}
		for _, session := range attention.Sessions {
			question := session.Question
			if question == nil || seenQuestions[question.Id] {
				continue
			}
			seenQuestions[question.Id] = true
			if !seed {
				notices.show(cx, host.target, hostMessage{Kind: "ask", BotID: session.BotId, SessionSeg: sessionSegment(session),
					ItemID: question.Id, Title: locales.QuestionNotification(cx), Body: question.Text})
			}
		}
	})
	cx.Cleanup(func() {
		cancel()
		host.setBadge(cx, notices, 0)
		host.status.reset()
	})
	return s
}

func (s *workspaceStore) invalidate(topic string) {
	for listener := range s.listeners[topic] {
		listener.refresh()
	}
}

// One request per resource can run at a time. An invalidation during a request
// queues a refresh so the newer data cannot be overwritten by an older response.
func workspaceFeed[T any](ctx context.Context, post func(func()), fetch func(context.Context) (T, error), set func(T), expire func()) func() {
	wake := make(chan struct{}, 1)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-wake:
				if ctx.Err() != nil {
					return
				}
				value, err := fetch(ctx)
				if errors.Is(err, errDexAuthRequired) {
					expire()
					return
				}
				if err == nil {
					post(func() { set(value) })
				}
			}
		}
	}()
	return func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

func sessionSegment(session api.BoardAttentionSession) string {
	if session.Main {
		return "main"
	}
	return strconv.FormatInt(session.Id, 10)
}

// Match Web's board-attention.ts and native-host.ts. Held events have no bot.
func attentionForBot(attention *api.BoardAttention, botID string) (count, working int) {
	if attention == nil {
		return 0, 0
	}
	match := func(id string) bool { return botID == "" || id == botID }
	for _, session := range attention.Sessions {
		if !match(session.BotId) {
			continue
		}
		if sessionWaits(session) {
			count++
		}
		if session.Busy {
			working++
		}
	}
	for _, result := range attention.Results {
		if match(result.BotId) {
			count++
		}
	}
	for _, automation := range attention.Automations {
		if automation.Setup && match(automation.BotId) {
			count++
		}
	}
	for _, review := range attention.TaskReviews {
		if match(review.AssigneeBotId) {
			count++
		}
	}
	return count, working
}

func (s *workspaceStore) attentionCount() int {
	count, _ := attentionForBot(s.attention.Get(), "")
	if held := s.held.Get(); held != nil {
		count += int(held.Total)
	}
	return count
}

func sessionWaits(c api.BoardAttentionSession) bool {
	return c.State == api.BoardAttentionSessionStateAttention || c.Question != nil
}

func (s *workspaceStore) sessionSummary(botID string) (api.SessionActivityState, int) {
	var first api.SessionActivityState
	var count int
	attention := s.attention.Get()
	if attention == nil {
		return first, count
	}
	for _, session := range attention.Sessions {
		if session.BotId != botID || session.Main {
			continue
		}
		state := boardSessionState(session, s.now())
		if sessionPriority(state) > sessionPriority(api.SessionActivityStateQueued) {
			continue
		}
		if count == 0 || sessionPriority(state) < sessionPriority(first) {
			first, count = state, 1
		} else if state == first {
			count++
		}
	}
	return first, count
}

type sidebarSession struct {
	id    int64
	title string
	state api.SessionActivityState
}

const idleSidebarAge = 7 * 24 * time.Hour

// sidebarSessions orders the Board candidates and appends the current Session if needed.
func (s *workspaceShell) sidebarSessions(botID string, route nativeRoute) []sidebarSession {
	var rows []sidebarSession
	states := make(map[int64]api.SessionActivityState)
	if attention := s.store.attention.Get(); attention != nil {
		now := s.store.now()
		for _, item := range attention.Sessions {
			if item.BotId == botID && !item.Main {
				states[item.Id] = boardSessionState(item, now)
			}
		}
		for _, item := range attention.Recent {
			if item.BotId == botID {
				state, found := states[item.Id]
				if !found {
					if item.UpdatedAt < now-idleSidebarAge.Milliseconds() {
						continue
					}
					state = api.SessionActivityStateIdle
				}
				rows = append(rows, sidebarSession{id: item.Id, title: item.Title, state: state})
			}
		}
	}
	slices.SortFunc(rows, func(a, b sidebarSession) int {
		aWait, bWait := a.state == api.SessionActivityStateAttention, b.state == api.SessionActivityStateAttention
		if aWait != bWait {
			if aWait {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.id, a.id)
	})
	if route.kind == routeChat && route.botID == botID && route.sessionID > 0 && !slices.ContainsFunc(rows, func(row sidebarSession) bool { return row.id == route.sessionID }) {
		if main := s.chatSessionMain.Get(); main != nil && !*main {
			rows = append(rows, sidebarSession{id: route.sessionID, title: s.chatSessionName.Get(), state: states[route.sessionID]})
		}
	}
	return rows
}

func (s *workspaceStore) botStatus(bot api.Bot) string {
	count, working := attentionForBot(s.attention.Get(), bot.ID)
	if count > 0 {
		return "needs"
	}
	if working > 0 || bot.Activity != nil && bot.Activity.ActiveSessions > 0 {
		return "working"
	}
	return ""
}

func workspaceStatusOf(attention *api.BoardAttention, held *api.ListHeldEvents200JSONResponse) workspaceStatus {
	count, working := attentionForBot(attention, "")
	if held != nil {
		count += int(held.Total)
	}
	status := workspaceStatus{Attention: count, Working: working}
	if count == 0 && working == 0 {
		return status
	}
	status.Route = "/board"
	for _, session := range attention.Sessions {
		if !sessionWaits(session) && (working == 0 || !session.Busy) {
			continue
		}
		status.Title = session.Title
		if notificationSegment(session.BotId) {
			switch {
			case session.Main:
				status.Route = "/b/" + session.BotId
			case session.Id > 0 && session.Id <= 1<<53-1:
				status.Route = "/b/" + session.BotId + "/s/" + sessionSegment(session)
			}
		}
		break
	}
	return status
}

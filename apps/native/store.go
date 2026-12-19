package main

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

// workspaceStore keeps only the data that the shell and OS surfaces need.
// The workspace scope owns the signals and topic listeners.
type workspaceStore struct {
	bots             *core.Signal[[]api.Bot]
	attention        *core.Signal[*api.BoardAttention]
	attentionProblem *core.Signal[string]
	refreshBots      func(func())
	refreshAttention func()
	held             *core.Signal[*api.ListHeldEvents200JSONResponse]
	cliCount         *core.Signal[int]
	providerErrors   *core.Signal[int]
	connected        *core.Signal[bool]
	now              func() int64
	listeners        map[string]map[*topicListener]struct{}
	avatarImages     *core.Signal[map[string][]byte]
	avatarInflight   map[string]bool
	avatarMu         sync.Mutex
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
		bots:             core.NewSignalFunc[[]api.Bot](cx, nil, nil),
		attention:        core.NewSignal[*api.BoardAttention](cx, nil),
		attentionProblem: core.NewSignal(cx, ""),
		held:             core.NewSignal[*api.ListHeldEvents200JSONResponse](cx, nil),
		cliCount:         core.NewSignal(cx, 0),
		providerErrors:   core.NewSignal(cx, 0),
		connected:        core.NewSignal(cx, false),
		listeners:        make(map[string]map[*topicListener]struct{}),
	}
	now := core.NewSignal(cx, time.Now().UnixMilli())
	s.now = now.Get
	s.avatarImages = core.NewSignalFunc(cx, map[string][]byte{}, func(_, _ map[string][]byte) bool { return false })
	s.avatarInflight = map[string]bool{}
	post := func(apply func()) {
		cx.Post(func() {
			if ctx.Err() == nil {
				apply()
			}
		})
	}
	expire := func() { post(onAuthExpired) }
	manual := make(chan func(), 1)
	s.refreshBots = func(done func()) {
		select {
		case manual <- done:
		default:
			done()
		}
	}
	refreshBots := workspaceFeedWithRefresh(ctx, post, client.ListBots, func(bots []api.Bot) {
		s.bots.Set(bots)
		s.loadAvatarImages(ctx, client, bots, post)
	}, expire, manual)
	refreshAttention := workspaceFeed(ctx, post, func(ctx context.Context) (*api.BoardAttention, error) {
		data, err := client.GetBoardAttention(ctx)
		post(func() {
			if err != nil {
				s.attentionProblem.Set(viewError(err))
			} else {
				s.attentionProblem.Set("")
			}
		})
		return data, err
	}, s.attention.Set, expire)
	s.refreshAttention = refreshAttention
	refreshHeld := workspaceFeed(ctx, post, client.ListHeldEvents, s.held.Set, expire)
	refreshSettings := workspaceFeed(ctx, post, client.GetSettings, func(settings *api.Settings) {
		errors, cli := 0, 0
		for _, p := range settings.Providers {
			if p.Error != nil && *p.Error != "" {
				errors++
			}
			if p.Api == "oar" {
				cli++
			}
		}
		s.providerErrors.Set(errors)
		s.cliCount.Set(cli)
	}, expire)
	var tick func()
	tick = func() {
		now.Set(time.Now().UnixMilli())
		if attention := s.attention.GetUntracked(); s.connected.GetUntracked() && attention != nil && slices.ContainsFunc(attention.Sessions, func(session api.BoardAttentionSession) bool {
			return session.Busy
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
		refreshSettings()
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
			case "settings":
				refreshSettings()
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
				notices.show(cx, host.target, hostMessage{
					Kind:       "ask",
					BotID:      session.BotId,
					SessionSeg: sessionSegment(session),
					ItemID:     question.Id,
					Title:      questionNotificationTitle(locales.QuestionNotification(cx), session, s.bots.GetUntracked()),
					Body:       question.Text,
				})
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

// loadAvatarImages fetches the uploaded avatar of every Bot that has one and is
// not already in flight. A Bots refresh re-fetches them all, so a replaced
// upload (same Bot, new image) reaches the shell without a cache key.
func (s *workspaceStore) loadAvatarImages(ctx context.Context, client *workspaceClient, bots []api.Bot, post func(func())) {
	want := map[string]bool{}
	for _, bot := range bots {
		if bot.Avatar == "upload" {
			want[bot.ID] = true
		}
	}
	s.avatarMu.Lock()
	for id := range s.avatarImages.GetUntracked() {
		if !want[id] {
			next := map[string][]byte{}
			maps.Copy(next, s.avatarImages.GetUntracked())
			for kept := range next {
				if !want[kept] {
					delete(next, kept)
				}
			}
			s.avatarImages.Set(next)
			break
		}
	}
	var fetch []string
	for id := range want {
		if !s.avatarInflight[id] {
			s.avatarInflight[id] = true
			fetch = append(fetch, id)
		}
	}
	s.avatarMu.Unlock()
	for _, id := range fetch {
		go func(botID string) {
			data, err := client.BotAvatarImage(ctx, botID)
			s.avatarMu.Lock()
			delete(s.avatarInflight, botID)
			s.avatarMu.Unlock()
			if err != nil || len(data) == 0 {
				return
			}
			post(func() {
				next := map[string][]byte{}
				maps.Copy(next, s.avatarImages.GetUntracked())
				next[botID] = data
				s.avatarImages.Set(next)
			})
		}(id)
	}
}

func (s *workspaceStore) invalidate(topic string) {
	for listener := range s.listeners[topic] {
		listener.refresh()
	}
}

// One request per resource can run at a time. An invalidation during a request
// queues a refresh so the newer data cannot be overwritten by an older response.
// Transient fetch failures retry with bounded backoff so startup cannot stall
// with an empty store if an initial request times out under load.
func workspaceFeed[T any](ctx context.Context, post func(func()), fetch func(context.Context) (T, error), set func(T), expire func()) func() {
	return workspaceFeedWithRefresh(ctx, post, fetch, set, expire, nil)
}

func workspaceFeedWithRefresh[T any](ctx context.Context, post func(func()), fetch func(context.Context) (T, error), set func(T), expire func(), manual <-chan func()) func() {
	const initialRetry = 250 * time.Millisecond
	const maxRetry = 4 * time.Second
	wake := make(chan struct{}, 1)
	go func() {
		var retry <-chan time.Time
		var timer *time.Timer
		stopRetry := func() {
			if timer != nil {
				timer.Stop()
				timer = nil
				retry = nil
			}
		}
		defer stopRetry()
		delay := initialRetry
		for {
			var done func()
			select {
			case <-ctx.Done():
				return
			case done = <-manual:
				stopRetry()
			case <-wake:
				stopRetry()
			case <-retry:
				timer = nil
				retry = nil
			}
			if ctx.Err() != nil {
				return
			}
			value, err := fetch(ctx)
			if done != nil {
				post(done)
			}
			if errors.Is(err, errDexAuthRequired) {
				expire()
				return
			}
			if err == nil {
				delay = initialRetry
				post(func() { set(value) })
				continue
			}
			if ctx.Err() != nil {
				return
			}
			timer = time.NewTimer(delay)
			retry = timer.C
			delay = min(maxRetry, delay*2)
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
	for _, automation := range attention.Automations {
		if automation.Setup && match(automation.BotId) {
			count++
		}
	}
	if attention.TaskAttention != nil {
		for _, item := range *attention.TaskAttention {
			if match(item.AssigneeBotId) {
				count++
			}
		}
	}
	return count, working
}

// Match Web's botStatus: only the Bot's Main session lights its status dot.
func botStatusFor(attention *api.BoardAttention, botID string, now int64) string {
	if attention == nil {
		return ""
	}
	needs, working := false, false
	for _, session := range attention.Sessions {
		if !session.Main || session.BotId != botID {
			continue
		}
		state := boardSessionState(session, now)
		if session.Question != nil || state == api.SessionActivityStateAttention || state == sessionStalledState {
			needs = true
		}
		if state == api.SessionActivityStateRunning || state == api.SessionActivityStateQueued {
			working = true
		}
	}
	if needs {
		return "needs"
	}
	if working {
		return "working"
	}
	return ""
}

func questionNotificationTitle(base string, session api.BoardAttentionSession, bots []api.Bot) string {
	var parts []string
	if session.TaskKey != nil {
		if key := strings.TrimSpace(*session.TaskKey); key != "" {
			parts = append(parts, key)
		}
	}
	if !session.Main || len(parts) > 0 {
		botName := strings.TrimSpace(session.BotId)
		for _, bot := range bots {
			if bot.ID == session.BotId {
				if name := strings.TrimSpace(bot.Name); name != "" {
					botName = name
				}
				break
			}
		}
		if botName != "" {
			parts = append(parts, botName)
		}
	}
	if len(parts) == 0 {
		return base
	}
	return base + " · " + strings.Join(parts, " · ")
}

func (s *workspaceStore) attentionCount() int {
	count, _ := workspaceCounts(s.attention.Get(), s.held.Get())
	return count
}

func sessionWaits(c api.BoardAttentionSession) bool {
	return c.State == api.BoardAttentionSessionStateAttention || c.Question != nil
}

func (s *workspaceStore) botStatus(bot api.Bot) string {
	now := time.Now().UnixMilli()
	if s.now != nil {
		now = s.now()
	}
	return botStatusFor(s.attention.Get(), bot.ID, now)
}

func workspaceCounts(attention *api.BoardAttention, held *api.ListHeldEvents200JSONResponse) (int, int) {
	count, working := attentionForBot(attention, "")
	if held != nil {
		count += int(held.Total)
	}
	return count, working
}

func workspaceStatusOf(attention *api.BoardAttention, held *api.ListHeldEvents200JSONResponse) workspaceStatus {
	count, working := workspaceCounts(attention, held)
	status := workspaceStatus{Attention: count, Working: working}
	if count == 0 && working == 0 {
		return status
	}
	status.Route = "/board"
	if attention == nil {
		return status
	}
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

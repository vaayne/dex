package main

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/widget"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/engine"
)

// The notification feed stays live when the OS suspends the Web pane.
type workspaceStore struct {
	attention      *core.Signal[*api.BoardAttention]
	held           *core.Signal[*api.ListHeldEvents200JSONResponse]
	cliCount       *core.Signal[int]
	connected      *core.Signal[bool]
	avatarImages   *core.Signal[map[string][]byte]
	avatarInflight map[string]bool
	avatarBots     func() []navigationBot
	avatarMu       sync.Mutex
}

func startWorkspaceStore(cx *core.Scope, client *workspaceClient, host *workspaceHost, notices *nativeNotifications, onAuthExpired func()) *workspaceStore {
	ctx, cancel := context.WithCancel(cx.Context())
	s := &workspaceStore{
		attention: core.NewSignal[*api.BoardAttention](cx, nil),
		held:      core.NewSignal[*api.ListHeldEvents200JSONResponse](cx, nil),
		cliCount:  core.NewSignal(cx, 0), connected: core.NewSignal(cx, false),
	}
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
	cx.Effect(func() { s.loadAvatarImages(ctx, client, s.avatarBots(), post, false) })
	refreshAvatars := func() {
		post(func() { s.loadAvatarImages(ctx, client, s.avatarBots(), post, true) })
	}
	refreshAttention := workspaceFeed(ctx, post, client.GetBoardAttention, s.attention.Set, expire)
	refreshHeld := workspaceFeed(ctx, post, client.ListHeldEvents, s.held.Set, expire)
	refreshSettings := workspaceFeed(ctx, post, client.GetSettings, func(settings *api.Settings) {
		cli := 0
		for _, p := range settings.Providers {
			if p.Api == "oar" {
				cli++
			}
		}
		s.cliCount.Set(cli)
	}, expire)
	var tick func()
	tick = func() {
		if attention := s.attention.GetUntracked(); s.connected.GetUntracked() && attention != nil && slices.ContainsFunc(attention.Sessions, func(session api.BoardAttentionSession) bool {
			return session.Busy
		}) {
			refreshAttention()
		}
		cx.AfterFunc(15*time.Second, tick)
	}
	cx.AfterFunc(15*time.Second, tick)
	board := func() { refreshAttention(); refreshHeld() }
	go client.streamChanges(ctx, func() {
		board()
		refreshAvatars()
		refreshSettings()
		post(func() { s.connected.Set(true) })
	}, func(topics []string) {
		for _, topic := range topics {
			switch topic {
			case "board":
				board()
			case "bots":
				refreshAvatars()
			case "settings":
				refreshSettings()
			}
		}
	}, expire, func() { post(func() { s.connected.Set(false) }) })

	type mainStream struct {
		sessionID int64
		cancel    context.CancelFunc
	}
	mainTranscripts := core.NewSignalFunc(cx, map[string]mainTranscriptSummary{}, maps.Equal)
	mainStreams := map[string]mainStream{}
	syncMainStreams := func(attention *api.BoardAttention) {
		wantRunning := map[string]int64{}
		presentMain := map[string]bool{}
		if widget.ActivitiesEnabled() && client != nil && attention != nil {
			for _, session := range attention.Sessions {
				if !session.Main || session.BotId == "" || session.Id <= 0 {
					continue
				}
				presentMain[session.BotId] = true
				if session.State == api.BoardAttentionSessionStateRunning || session.Busy {
					wantRunning[session.BotId] = session.Id
				}
			}
		}
		for botID, stream := range mainStreams {
			if id, ok := wantRunning[botID]; !ok || id != stream.sessionID {
				stream.cancel()
				delete(mainStreams, botID)
			}
		}
		// Keep a bot's last transcript summary (for example, a failure reason)
		// until its Main session leaves the attention feed.
		if cur := mainTranscripts.GetUntracked(); len(cur) > 0 {
			prune := false
			for botID := range cur {
				if !presentMain[botID] {
					prune = true
					break
				}
			}
			if prune {
				next := make(map[string]mainTranscriptSummary, len(cur))
				for botID, summary := range cur {
					if presentMain[botID] {
						next[botID] = summary
					}
				}
				mainTranscripts.Set(next)
			}
		}
		for botID, sessionID := range wantRunning {
			if _, ok := mainStreams[botID]; ok {
				continue
			}
			subCtx, subCancel := context.WithCancel(ctx)
			mainStreams[botID] = mainStream{sessionID: sessionID, cancel: subCancel}
			go streamMainTranscript(subCtx, client, botID, sessionID, func(summary mainTranscriptSummary) {
				post(func() {
					if subCtx.Err() != nil {
						return
					}
					cur := mainTranscripts.GetUntracked()
					if prev, ok := cur[botID]; ok && prev == summary {
						return
					}
					next := make(map[string]mainTranscriptSummary, len(cur)+1)
					maps.Copy(next, cur)
					next[botID] = summary
					mainTranscripts.Set(next)
				})
			}, expire)
		}
	}
	unregisterAction := setWidgetActionHandler(func(press widget.ActivityPress) {
		host.status.handleAction(ctx, client, press, board)
	})

	var seenQuestions map[string]bool
	var lastStatus *workspaceStatus
	cx.Effect(func() {
		attention, held := s.attention.Get(), s.held.Get()
		transcripts := mainTranscripts.Get()
		var bots []navigationBot
		if s.avatarBots != nil {
			bots = s.avatarBots()
		}
		if attention == nil {
			syncMainStreams(nil)
			return
		}
		next := workspaceStatusOf(attention, held)
		if lastStatus == nil || *lastStatus != next {
			host.setBadge(cx, notices, next.Attention)
			host.status.updateWidget(host.target, next)
			lastStatus = &next
		}
		syncMainStreams(attention)
		host.status.syncMainActivities(host.target, mainActivityInputs(attention, bots, transcripts), time.Now())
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
					Title:      questionNotificationTitle(locales.QuestionNotification(cx), session, bots),
					Body:       question.Text,
				})
			}
		}
	})
	cx.Cleanup(func() {
		unregisterAction()
		for _, stream := range mainStreams {
			stream.cancel()
		}
		clear(mainStreams)
		cancel()
		host.setBadge(cx, notices, 0)
		host.status.reset()
	})
	return s
}

func streamMainTranscript(ctx context.Context, client *workspaceClient, botID string, sessionID int64, onSummary func(mainTranscriptSummary), expire func()) {
	const retryDelay = 2 * time.Second
	path := sessionPath(botID, sessionID)
	var (
		hasPrev bool
		prev    mainTranscriptSummary
	)
	for ctx.Err() == nil {
		var state transcriptState
		var lastRetry *engine.Retry
		err := client.readTranscript(ctx, path, func(e transcriptEvent) {
			state.apply(e)
			switch e.Type {
			case "snapshot", "run":
				lastRetry = e.Retry
			}
			summary := summarizeMainTranscript(state, lastRetry)
			if !hasPrev || summary != prev {
				hasPrev = true
				prev = summary
				onSummary(summary)
			}
		})
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errDexAuthRequired) {
			expire()
			return
		}
		timer := time.NewTimer(retryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func mainActivityInputs(attention *api.BoardAttention, bots []navigationBot, transcripts map[string]mainTranscriptSummary) []mainActivityInput {
	if attention == nil {
		return nil
	}
	botNames := make(map[string]string, len(bots))
	for _, bot := range bots {
		if name := strings.TrimSpace(bot.Name); name != "" {
			botNames[bot.ID] = name
		}
	}
	var out []mainActivityInput
	for _, session := range attention.Sessions {
		if !session.Main {
			continue
		}
		in := mainActivityInput{
			BotID:      session.BotId,
			BotName:    cmp.Or(botNames[session.BotId], session.BotId),
			SessionID:  session.Id,
			State:      session.State,
			Busy:       session.Busy,
			Question:   session.Question,
			Transcript: transcripts[session.BotId],
		}
		if session.Since != nil {
			in.Since = *session.Since
		}
		if session.StalledAt != nil {
			in.StalledAt = *session.StalledAt
		}
		if session.ToolStartedAt != nil {
			in.ToolStartedAt = *session.ToolStartedAt
		}
		if session.ActiveMonitors != nil {
			in.ActiveMonitors = *session.ActiveMonitors
		}
		if session.TaskKey != nil {
			in.TaskKey = *session.TaskKey
		}
		if session.TaskTitle != nil {
			in.TaskTitle = *session.TaskTitle
		}
		out = append(out, in)
	}
	return out
}

// A replacement upload keeps the same avatar name. Refresh it on a Bots
// change or reconnect. Other navigation snapshots only need missing images.
func (s *workspaceStore) loadAvatarImages(ctx context.Context, client *workspaceClient, bots []navigationBot, post func(func()), refresh bool) {
	if bots == nil {
		return
	}
	want := map[string]bool{}
	for _, bot := range bots {
		if bot.Avatar == "upload" && notificationSegment(bot.ID) {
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
		if !s.avatarInflight[id] && (refresh || s.avatarImages.GetUntracked()[id] == nil) {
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

// One request per resource can run at a time. An invalidation during a request
// queues a refresh so the newer data cannot be overwritten by an older response.
// Transient fetch failures retry with bounded backoff so startup cannot stall
// with an empty store if an initial request times out under load.
func workspaceFeed[T any](ctx context.Context, post func(func()), fetch func(context.Context) (T, error), set func(T), expire func()) func() {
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

			select {
			case <-ctx.Done():
				return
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

func questionNotificationTitle(base string, session api.BoardAttentionSession, bots []navigationBot) string {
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

func sessionWaits(c api.BoardAttentionSession) bool {
	return c.State == api.BoardAttentionSessionStateAttention || c.Question != nil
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

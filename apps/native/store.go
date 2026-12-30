package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"maps"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/widget"
	"github.com/vaayne/dex/apps/native/locales"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/engine"
)

type botAvatarKey struct {
	target, botID, avatar string
}

type botAvatarImage struct {
	activityAvatarImages
	digest [sha256.Size]byte
	etag   string
}

// The notification feed stays live when the OS suspends the Web pane.
type workspaceStore struct {
	attention       *core.Signal[*api.BoardAttention]
	held            *core.Signal[*api.ListHeldEvents200JSONResponse]
	connected       *core.Signal[bool]
	feedFailed      *core.Signal[bool]
	retry           func()
	setMainPreviews func(bool)
	setNativeNav    func(bool)
	bots            *core.Signal[[]api.Bot]
}

func startWorkspaceStore(cx *core.Scope, client *workspaceClient, host *workspaceHost, notices *nativeNotifications, onAuthExpired func()) *workspaceStore {
	ctx, cancel := context.WithCancel(cx.Context())
	s := &workspaceStore{
		attention: core.NewSignal[*api.BoardAttention](cx, nil),
		held:      core.NewSignal[*api.ListHeldEvents200JSONResponse](cx, nil),
		bots:      core.NewSignalFunc(cx, []api.Bot(nil), nil), connected: core.NewSignal(cx, false),
	}
	post := func(apply func()) {
		cx.Post(func() {
			if ctx.Err() == nil {
				apply()
			}
		})
	}
	expire := func() { post(onAuthExpired) }
	s.feedFailed = core.NewSignal(cx, false)
	botsFailed, boardFailed := false, false
	report := func(failed *bool, err error) {
		post(func() { *failed = err != nil; s.feedFailed.Set(botsFailed || boardFailed) })
	}
	var previews atomic.Bool
	refreshAttention := workspaceFeed(ctx, post, func(ctx context.Context) (*api.BoardAttention, error) {
		v, err := client.GetBoardAttention(ctx, previews.Load())
		report(&boardFailed, err)
		return v, err
	}, s.attention.Set, expire)
	s.setMainPreviews = func(enabled bool) {
		previews.Store(enabled)
		refreshAttention()
	}
	refreshHeld := workspaceFeed(ctx, post, client.ListHeldEvents, s.held.Set, expire)
	avatars := core.NewSignalFunc(cx, map[botAvatarKey]botAvatarImage{}, nil)
	var cancelAvatarRefresh context.CancelFunc
	// Mac uses Web navigation. Only a negotiated native sidebar needs the
	// Bot list there. Mobile also uses the list for Live Activities.
	mac := cx.Env().OS() == core.OSMacOS
	var nativeNav atomic.Bool
	loadBots := workspaceFeed(ctx, post, func(ctx context.Context) ([]api.Bot, error) {
		v, err := client.ListBots(ctx)
		report(&botsFailed, err)
		return v, err
	}, func(bots []api.Bot) {
		s.bots.Set(bots)
		if runtime.GOOS == "android" || !widget.ActivitiesEnabled() {
			return
		}
		if cancelAvatarRefresh != nil {
			cancelAvatarRefresh()
		}
		refreshCtx, cancel := context.WithCancel(ctx)
		cancelAvatarRefresh = cancel
		// Invalidate uploads only when the Bot list refreshes. Posting image
		// results updates the activity but does not start another request.
		prev := avatars.GetUntracked()
		next := make(map[botAvatarKey]botAvatarImage)
		for _, b := range bots {
			if b.Avatar != bot.AvatarUpload {
				continue
			}
			key := botAvatarKey{host.target, b.ID, bot.AvatarUpload}
			cached := prev[key]
			if len(cached.large) > 0 {
				next[key] = cached
			}
			go func() {
				data, etag, err := client.GetBotAvatarImage(refreshCtx, key.botID, cached.etag)
				if err == nil && data == nil {
					return
				}
				var image botAvatarImage
				if err == nil {
					image.activityAvatarImages, err = makeActivityAvatars(data)
					image.digest = sha256.Sum256(data)
					image.etag = etag
				}
				post(func() {
					if refreshCtx.Err() != nil {
						return
					}
					current := maps.Clone(avatars.GetUntracked())
					if err != nil {
						delete(current, key)
					} else {
						current[key] = image
					}
					avatars.Set(current)
				})
			}()
		}
		avatars.Set(next)
	}, expire)
	refreshBots := func() {
		if !mac || nativeNav.Load() {
			loadBots()
		}
	}
	s.setNativeNav = func(active bool) {
		if mac && !nativeNav.Swap(active) && active {
			loadBots()
		}
	}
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
	s.retry = func() { refreshAttention(); refreshBots() }
	go client.streamChanges(ctx, func() {
		board()
		refreshBots()
		post(func() { s.connected.Set(true) })
	}, func(topics []string) {
		for _, topic := range topics {
			switch topic {
			case "board":
				board()
			case "bots":
				refreshBots()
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
		bots := s.bots.Get()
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
		var images map[botAvatarKey]botAvatarImage
		if s.connected.Get() {
			images = avatars.Get()
		}
		host.status.syncMainActivities(host.target, mainActivityInputs(host.target, attention, bots, transcripts, images), time.Now())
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
				show := func(bots []api.Bot) {
					notices.show(cx, host.target, hostMessage{
						Kind:       "ask",
						BotID:      session.BotId,
						SessionSeg: sessionSegment(session),
						ItemID:     question.Id,
						Title:      questionNotificationTitle(locales.QuestionNotification(cx), session, bots),
						Body:       question.Text,
					})
				}
				if !mac || nativeNav.Load() || (session.Main && session.TaskKey == nil) {
					show(bots)
					continue
				}
				// Look up the display name only for a new notification. The
				// title falls back to the Bot ID if the lookup fails.
				go func() {
					lookup, cancel := context.WithTimeout(ctx, workspaceProbeTimeout)
					defer cancel()
					var b api.Bot
					if err := client.doJSON(lookup, http.MethodGet, botPath(session.BotId), nil, &b); errors.Is(err, errDexAuthRequired) {
						expire()
						return
					} else if err != nil {
						post(func() { show(nil) })
						return
					}
					post(func() { show([]api.Bot{b}) })
				}()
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

func mainActivityInputs(target string, attention *api.BoardAttention, bots []api.Bot, transcripts map[string]mainTranscriptSummary, avatars map[botAvatarKey]botAvatarImage) []mainActivityInput {
	if attention == nil {
		return nil
	}
	byID := make(map[string]api.Bot, len(bots))
	for _, b := range bots {
		byID[b.ID] = b
	}
	var out []mainActivityInput
	for _, session := range attention.Sessions {
		if !session.Main {
			continue
		}
		b := byID[session.BotId]
		avatar := b.Avatar
		in := mainActivityInput{
			BotID:       session.BotId,
			BotName:     cmp.Or(b.Name, session.BotId),
			Avatar:      avatar,
			AvatarImage: avatars[botAvatarKey{target, session.BotId, avatar}],
			SessionID:   session.Id,
			State:       session.State,
			Busy:        session.Busy,
			Question:    session.Question,
			Transcript:  transcripts[session.BotId],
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

func sessionWaits(c api.BoardAttentionSession) bool {
	return c.State == api.BoardAttentionSessionStateAttention || c.Question != nil
}

func workspaceCounts(attention *api.BoardAttention, held *api.ListHeldEvents200JSONResponse) (int, int) {
	count, working := attentionForBot(attention, "")
	if attention != nil && attention.AttentionCount != nil {
		return *attention.AttentionCount, working
	}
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

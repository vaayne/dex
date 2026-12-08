package main

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/engine"
)

// The server streams the engine projection plus child and notification events.
type transcriptEvent struct {
	engine.Event           `json:"-"`
	SessionID              int64                      `json:"sessionId"`
	BotID                  string                     `json:"botId"`
	State                  string                     `json:"state"`
	Initial                bool                       `json:"initial"`
	Notifications          []api.TimelineNotification `json:"notifications"`
	NextBeforeNotification string                     `json:"nextBeforeNotification"`
}

type transcriptCursor struct {
	items         int64
	notifications string
}

type transcriptHistory struct {
	Items                  []engine.Item              `json:"items"`
	NextBefore             int64                      `json:"nextBefore"`
	Notifications          []api.TimelineNotification `json:"notifications"`
	NextBeforeNotification string                     `json:"nextBeforeNotification"`
}

type childStatus struct{ botID, state string }

type transcriptState struct {
	live, older    []engine.Item
	running        bool
	runTarget      string
	snapshot       bool
	cursor         transcriptCursor
	snapshotBefore int64
	noticeHead     string
	children       map[int64]childStatus
	notices        []api.TimelineNotification
}

func (s *transcriptState) apply(e transcriptEvent) {
	switch e.Type {
	case "snapshot":
		if !s.snapshot || s.snapshotBefore != e.HistoryBefore {
			s.cursor.items = e.HistoryBefore
		}
		s.snapshotBefore = e.HistoryBefore
		s.snapshot = true
		// A committed item can fall outside the server's new live window. Keep it
		// as history; discard old transient and queued items absent in the snapshot.
		committed := slices.DeleteFunc(slices.Clone(s.live), func(item engine.Item) bool { return item.EntryID == 0 })
		s.older = mergeTranscriptItems(s.older, committed)
		s.live = e.Items
		s.running, s.runTarget = e.Running, e.RunTarget
	case "run":
		s.running, s.runTarget = e.Running, e.RunTarget
	case "item":
		if e.Item == nil || e.Item.ID == "" {
			return
		}
		item := *e.Item
		at := slices.IndexFunc(s.live, func(i engine.Item) bool { return i.ID == item.ID })
		queued := slices.IndexFunc(s.live, func(i engine.Item) bool { return i.Queued })
		switch {
		case at >= 0:
			s.live[at] = item
			if !item.Queued && queued >= 0 && queued < at && isTranscriptPrompt(item.Kind) {
				copy(s.live[queued+1:at+1], s.live[queued:at])
				s.live[queued] = item
			}
		case !item.Queued && queued >= 0:
			s.live = slices.Insert(s.live, queued, item)
		default:
			s.live = append(s.live, item)
		}
	case "append":
		if at := slices.IndexFunc(s.live, func(i engine.Item) bool { return i.ID == e.ID }); at >= 0 {
			s.live[at].Text += e.Text
		}
	case "child":
		if s.children == nil {
			s.children = make(map[int64]childStatus)
		}
		if e.State == "unavailable" {
			delete(s.children, e.SessionID)
		} else {
			s.children[e.SessionID] = childStatus{e.BotID, e.State}
		}
	case "notifications":
		if e.Initial && len(e.Notifications) > 0 && s.noticeHead != e.Notifications[0].Id {
			s.noticeHead = e.Notifications[0].Id
			s.cursor.notifications = e.NextBeforeNotification
		}
		s.notices = mergeTimelineNotices(s.notices, e.Notifications)
	}
	if !s.running {
		s.runTarget = ""
	}
}

func isTranscriptPrompt(kind string) bool {
	switch kind {
	case "user", "session_result", "wake", "task_wake", "boundary":
		return true
	}
	return false
}

func mergeTranscriptItems(older, current []engine.Item) []engine.Item {
	if len(older) == 0 {
		return slices.Clone(current)
	}
	ids := make(map[string]bool, len(current)+len(older))
	for _, i := range current {
		ids[i.ID] = true
	}
	var history []engine.Item
	for _, i := range older {
		if !ids[i.ID] {
			ids[i.ID] = true
			history = append(history, i)
		}
	}
	slices.SortStableFunc(history, func(a, b engine.Item) int { return cmp.Compare(a.EntryID, b.EntryID) })
	merged := make([]engine.Item, 0, len(history)+len(current))
	for _, i := range current {
		at := 0
		for at < len(history) && (i.Queued || i.EntryID > 0 && history[at].EntryID < i.EntryID) {
			at++
		}
		merged = append(merged, history[:at]...)
		history = history[at:]
		merged = append(merged, i)
	}
	return append(merged, history...)
}

func mergeTimelineNotices(a, b []api.TimelineNotification) []api.TimelineNotification {
	if len(b) == 0 {
		return a
	}
	byID := make(map[string]api.TimelineNotification, len(a)+len(b))
	for _, n := range a {
		byID[n.Id] = n
	}
	for _, n := range b {
		byID[n.Id] = n
	}
	out := make([]api.TimelineNotification, 0, len(byID))
	for _, n := range byID {
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b api.TimelineNotification) int {
		return cmp.Or(cmp.Compare(a.At, b.At), cmp.Compare(a.Id, b.Id))
	})
	return out
}

func (s *transcriptState) mergeHistory(page transcriptHistory, requested transcriptCursor) {
	s.older = mergeTranscriptItems(page.Items, s.older)
	if requested.items != 0 && s.cursor.items == requested.items {
		s.cursor.items = page.NextBefore
	}
	if requested.notifications != "" && s.cursor.notifications == requested.notifications {
		s.cursor.notifications = page.NextBeforeNotification
	}
	s.notices = mergeTimelineNotices(page.Notifications, s.notices)
}

func (s *transcriptState) items() []engine.Item { return mergeTranscriptItems(s.older, s.live) }

func (a *workspaceClient) history(ctx context.Context, path string, cursor transcriptCursor) (transcriptHistory, error) {
	q := make(url.Values)
	if cursor.items > 0 {
		q.Set("before", strconv.FormatInt(cursor.items, 10))
	}
	if cursor.notifications != "" {
		q.Set("beforeNotification", cursor.notifications)
	}
	return loadJSON[transcriptHistory](ctx, a, path+"/history?"+q.Encode())
}

func (a *workspaceClient) readTranscript(ctx context.Context, path string, receive func(transcriptEvent)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	seen := false
	var malformed error
	err := a.streamSession(ctx, path+"/events", func(kind string, raw []byte) {
		var e transcriptEvent
		if kind == "child" || kind == "notifications" {
			malformed = json.Unmarshal(raw, &e)
		} else {
			malformed = json.Unmarshal(raw, &e.Event)
		}
		if malformed != nil {
			cancel()
			return
		}
		e.Type = cmp.Or(kind, e.Type)
		seen = seen || e.Type == "snapshot"
		if !seen {
			malformed = errors.New("session stream started without a snapshot")
			cancel()
			return
		}
		receive(e)
	})
	return cmp.Or(malformed, err)
}

func (a *workspaceClient) followTranscript(ctx context.Context, path string, receive func(transcriptEvent), disconnected func(), authExpired func()) {
	delay := time.Second
	for ctx.Err() == nil {
		err := a.readTranscript(ctx, path, func(e transcriptEvent) {
			if e.Type == "snapshot" {
				delay = time.Second
			}
			receive(e)
		})
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errDexAuthRequired) {
			authExpired()
			return
		}
		disconnected()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(2*delay, 15*time.Second)
	}
}

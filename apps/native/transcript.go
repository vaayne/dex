package main

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"slices"
	"strconv"

	"github.com/recally-io/dex/internal/engine"
)

type transcriptEvent struct{ engine.Event }

type transcriptHistory struct {
	Items      []engine.Item `json:"items"`
	NextBefore int64         `json:"nextBefore"`
}

type transcriptState struct {
	live      []engine.Item
	running   bool
	runTarget string
}

func (s *transcriptState) apply(e transcriptEvent) {
	switch e.Type {
	case "snapshot":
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

func (a *workspaceClient) history(ctx context.Context, path string, before int64) (transcriptHistory, error) {
	return loadJSON[transcriptHistory](ctx, a, path+"/history?before="+strconv.FormatInt(before, 10))
}

func (a *workspaceClient) readTranscript(ctx context.Context, path string, receive func(transcriptEvent)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	seen := false
	var malformed error
	err := a.streamSession(ctx, path+"/events", func(kind string, raw []byte) {
		var e transcriptEvent
		if kind == "child" || kind == "notifications" {
			return
		}
		malformed = json.Unmarshal(raw, &e.Event)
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

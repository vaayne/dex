package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

type routeKind uint8

const (
	routeChat routeKind = iota
	routeBoard
)

type appRoute struct {
	kind      routeKind
	botID     string
	sessionID int64 // 0 means Main session for botID
}

func parseRoute(raw string) appRoute {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "/" {
		return appRoute{kind: routeChat}
	}
	path := trimmed
	if u, err := url.Parse(trimmed); err == nil && u.Path != "" {
		path = u.Path
	}
	if path == "/board" || strings.HasPrefix(path, "/board/") {
		return appRoute{kind: routeBoard}
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) >= 2 && parts[0] == "b" && parts[1] != "" {
		botID, err := url.PathUnescape(parts[1])
		if err != nil || botID == "" {
			botID = parts[1]
		}
		if len(parts) >= 4 && parts[2] == "s" {
			if sid, err := strconv.ParseInt(parts[3], 10, 64); err == nil && sid > 0 {
				return appRoute{kind: routeChat, botID: botID, sessionID: sid}
			}
		}
		return appRoute{kind: routeChat, botID: botID}
	}
	return appRoute{kind: routeChat}
}

func formatRoute(r appRoute) string {
	switch r.kind {
	case routeBoard:
		return "/board"
	case routeChat:
		if r.botID == "" {
			return "/"
		}
		base := "/b/" + url.PathEscape(r.botID)
		if r.sessionID > 0 {
			return fmt.Sprintf("%s/s/%d", base, r.sessionID)
		}
		return base
	default:
		return "/"
	}
}

type transcriptState struct {
	live      []TranscriptItem
	running   bool
	runTarget string
}

func decodeTranscriptItem(raw jsontext.Value) (TranscriptItem, bool) {
	if len(raw) == 0 {
		return TranscriptItem{}, false
	}
	var meta struct {
		ID     string `json:"id"`
		Kind   string `json:"kind"`
		Queued bool   `json:"queued"`
		Text   string `json:"text"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil || meta.ID == "" {
		return TranscriptItem{}, false
	}
	return TranscriptItem{
		ID:     meta.ID,
		Kind:   meta.Kind,
		Queued: meta.Queued,
		Text:   meta.Text,
		Raw:    slices.Clone(raw),
	}, true
}

func isTranscriptPrompt(kind string) bool {
	switch kind {
	case "user", "session_result", "wake", "task_wake", "boundary":
		return true
	}
	return false
}

func (s *transcriptState) apply(eventKind string, raw jsontext.Value) bool {
	var e TranscriptEvent
	if err := json.Unmarshal(raw, &e); err != nil {
		return false
	}
	if eventKind != "" {
		e.Type = eventKind
	}
	switch e.Type {
	case "snapshot":
		items := make([]TranscriptItem, 0, len(e.Items))
		for _, itemRaw := range e.Items {
			if item, ok := decodeTranscriptItem(itemRaw); ok {
				items = append(items, item)
			}
		}
		s.live = items
		s.running, s.runTarget = e.Running, e.RunTarget
	case "run":
		s.running, s.runTarget = e.Running, e.RunTarget
	case "item":
		item, ok := decodeTranscriptItem(e.Item)
		if !ok {
			return false
		}
		at := slices.IndexFunc(s.live, func(i TranscriptItem) bool { return i.ID == item.ID })
		queued := slices.IndexFunc(s.live, func(i TranscriptItem) bool { return i.Queued })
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
		at := slices.IndexFunc(s.live, func(i TranscriptItem) bool { return i.ID == e.ID })
		if at < 0 {
			return false
		}
		s.live[at].Text += e.Text
		var obj map[string]jsontext.Value
		if err := json.Unmarshal(s.live[at].Raw, &obj); err == nil {
			if encoded, err := json.Marshal(s.live[at].Text); err == nil {
				obj["text"] = encoded
				if updated, err := json.Marshal(obj); err == nil {
					s.live[at].Raw = updated
				}
			}
		}
	default:
		return false
	}
	if !s.running {
		s.runTarget = ""
	}
	return true
}

func (s *transcriptState) rawItems() []jsontext.Value {
	out := make([]jsontext.Value, 0, len(s.live))
	for _, item := range s.live {
		if len(item.Raw) > 0 {
			out = append(out, item.Raw)
		}
	}
	return out
}

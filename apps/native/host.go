package main

import (
	"encoding/json/v2"

	"github.com/nsgo-dev/nsgo/core"
)

// workspaceHost holds OS events until the active workspace has an authenticated Shell.
// The root scope owns it. File reads post their results back to that scope.
type workspaceHost struct {
	target     string
	generation uint64
	send       func(string, any)
	ready      bool
	route      string
	shares     []sharedDraft
	status     nativeStatus
}

func (h *workspaceHost) switchTarget(target string) {
	if h.target == target {
		return
	}
	h.status.reset()
	*h = workspaceHost{target: target, generation: h.generation + 1}
}

func (h *workspaceHost) openRoute(route string) {
	if validStatusRoute(route) {
		h.route = route
		h.deliver()
	}
}

func (h *workspaceHost) setReady(ready bool) {
	h.ready = ready
	h.deliver()
}

func (h *workspaceHost) queueShare(generation uint64, draft sharedDraft) {
	if generation != h.generation || (draft.Text == "" && len(draft.Files) == 0) {
		return
	}
	h.shares = append(h.shares, draft)
	h.deliver()
}

func (h *workspaceHost) deliver() {
	if !h.ready || h.send == nil {
		return
	}
	if h.route != "" {
		h.send("dex-native-navigate", h.route)
		h.route = ""
	}
	for _, draft := range h.shares {
		h.send("dex-native-share", draft)
	}
	h.shares = nil
}

type hostMessage struct {
	Op         string `json:"op"`
	Kind       string `json:"kind"`
	BotID      string `json:"botId"`
	SessionSeg string `json:"sessionSeg"`
	ItemID     string `json:"itemId"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	Count      int    `json:"count"`
	Name       string `json:"name"`
	Working    int    `json:"working"`
	Attention  int    `json:"attention"`
	Route      string `json:"route"`
}

func (h *workspaceHost) receive(cx *core.Scope, local *localWorkspace, notices *nativeNotifications, raw string) {
	var msg hostMessage
	if err := json.Unmarshal([]byte(raw), &msg); err != nil {
		return
	}
	switch msg.Op {
	case "ready":
		h.setReady(true)
	case "unready":
		h.setReady(false)
	case "notify":
		notices.show(cx, h.target, msg)
	case "badge":
		notices.badge = max(msg.Count, 0)
		cx.SetBadge(notices.badge)
	case "status":
		if h.target != "" && msg.Working >= 0 && msg.Attention >= 0 && (msg.Route == "" || validStatusRoute(msg.Route)) {
			h.status.update(h.target, workspaceStatus{Working: msg.Working, Attention: msg.Attention, Title: msg.Title, Route: msg.Route})
		}
	case "haptic":
		playHostHaptic(cx, msg.Name)
	case "revealArtifact", "quickLookArtifact":
		openDesktopArtifact(cx, h.target, local, msg)
	}
}

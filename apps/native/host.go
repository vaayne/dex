package main

import (
	"encoding/json/v2"
	"slices"

	"github.com/nsgo-dev/nsgo/core"
)

// workspaceHost holds OS events until the active workspace has an authenticated Shell.
// The root scope owns it. File reads post their results back to that scope.
type workspaceHost struct {
	target       string
	generation   uint64
	send         func(string, any)
	ready        bool
	commands     bool
	chrome       bool
	onCommands   func(bool)
	onChrome     func(bool)
	onTitleBar   func()
	onContext    func(ready bool)
	onAppearance func(core.Appearance)
	mobile       *core.Signal[mobileNavigation]
	route        string
	shares       []sharedDraft
	status       nativeStatus
}

func (h *workspaceHost) switchTarget(target string) {
	if h.target == target {
		return
	}
	h.reset()
	h.status.reset()
	*h = workspaceHost{
		target: target, generation: h.generation + 1,
		onCommands: h.onCommands, onChrome: h.onChrome, onTitleBar: h.onTitleBar, onAppearance: h.onAppearance,
		mobile: h.mobile,
	}
	if h.mobile != nil {
		h.mobile.Set(mobileNavigation{})
	}
}

func (h *workspaceHost) openRoute(route string) {
	if validStatusRoute(route) {
		h.route = route
		h.deliver()
	}
}

func (h *workspaceHost) setReady(ready bool) {
	h.ready = ready
	if h.onContext != nil {
		h.onContext(ready)
	}
	if !ready {
		h.setCommands(false)
		h.setChrome(false)
		if h.mobile != nil {
			h.setMobileTabs(false)
		}
	}
	h.deliver()
}

func (h *workspaceHost) setCommands(commands bool) {
	if h.commands != commands {
		h.commands = commands
		if h.onCommands != nil {
			h.onCommands(commands)
		}
	}
}

func (h *workspaceHost) setChrome(chrome bool) {
	if h.chrome != chrome {
		h.chrome = chrome
		if h.onChrome != nil {
			h.onChrome(chrome)
		}
	}
}

func (h *workspaceHost) reset() {
	h.setReady(false)
	if h.onAppearance != nil {
		h.onAppearance(core.AppearanceSystem)
	}
}

func (h *workspaceHost) sendCommand(command string) {
	if h.commands && h.send != nil {
		h.send("dex-native-command", command)
	}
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
	MobileTabs bool   `json:"mobileTabs"`
	Tab        string `json:"tab"`
	CanGoBack  bool   `json:"canGoBack"`
	HideTabBar bool   `json:"hideTabBar"`
	Op         string `json:"op"`
	Commands   bool   `json:"commands"`
	Chrome     bool   `json:"chrome"`
	Value      string `json:"value"`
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
		mac := cx.Env().OS() == core.OSMacOS
		h.setCommands(msg.Commands && mac)
		h.setChrome(msg.Chrome && mac)
		if h.onTitleBar != nil {
			h.onTitleBar()
		}
		if h.commands && h.send != nil {
			h.send("dex-native-command-host", true)
		}
		if h.mobile != nil {
			h.setMobileTabs(msg.MobileTabs)
		}
	case "unready":
		h.reset()
	case "mobileNav":
		if h.ready && h.mobile != nil && h.mobile.Get().enabled {
			index := slices.Index(mobileTabNames[:], msg.Tab)
			if index < 0 {
				if msg.Tab != "none" {
					return
				}
				index = mobileTabCount
			}
			nav := h.mobile.Get()
			nav.activeTab = index
			nav.canGoBack, nav.hideTabBar = msg.CanGoBack, msg.HideTabBar
			h.mobile.Set(nav)
		}
	case "appearance":
		if h.ready && h.onAppearance != nil {
			switch msg.Value {
			case "light":
				h.onAppearance(core.AppearanceLight)
			case "dark":
				h.onAppearance(core.AppearanceDark)
			case "system":
				h.onAppearance(core.AppearanceSystem)
			}
		}
	case "notify":
		notices.show(cx, h.target, msg)
	case "badge":
		notices.badge = max(msg.Count, 0)
		cx.SetBadge(notices.badge)
		if h.mobile != nil {
			nav := h.mobile.Get()
			nav.badgeCount = notices.badge
			h.mobile.Set(nav)
		}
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

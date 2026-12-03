package main

import (
	"cmp"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/recally-io/dex/apps/native/locales"
)

const (
	maxShareFiles = 10
	maxShareBytes = 10 << 20
)

var mobileTabNames = [...]string{"bots", "board", "integrations", "settings"}

const mobileTabCount = len(mobileTabNames)

type mobileNavigation struct {
	enabled    bool
	activeTab  int
	canGoBack  bool
	hideTabBar bool
	badgeCount int
}

// Lucide icons matching the web sidebar (Bot, ListTodo, Cable, Settings) so iOS, Android, macOS, and web share one icon set.
var (
	botsTabIcon         = core.MustParseSVG([]byte(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 8V4H8"/><rect width="16" height="12" x="4" y="8" rx="2"/><path d="M2 14h2"/><path d="M20 14h2"/><path d="M15 13v2"/><path d="M9 13v2"/></svg>`))
	boardTabIcon        = core.MustParseSVG([]byte(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M13 5h8"/><path d="M13 12h8"/><path d="M13 19h8"/><path d="m3 17 2 2 4-4"/><rect x="3" y="4" width="6" height="6" rx="1"/></svg>`))
	integrationsTabIcon = core.MustParseSVG([]byte(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M17 19a1 1 0 0 1-1-1v-2a2 2 0 0 1 2-2h2a2 2 0 0 1 2 2v2a1 1 0 0 1-1 1z"/><path d="M17 21v-2"/><path d="M19 14V6.5a1 1 0 0 0-7 0v11a1 1 0 0 1-7 0V10"/><path d="M21 21v-2"/><path d="M3 5V3"/><path d="M4 10a2 2 0 0 1-2-2V6a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2a2 2 0 0 1-2 2z"/><path d="M7 5V3"/></svg>`))
	settingsTabIcon     = core.MustParseSVG([]byte(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831 2.34 2.34 0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 2.34 2.34 0 0 0-3.32-1.915 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915"/><circle cx="12" cy="12" r="3"/></svg>`))
)

func (h *workspaceHost) setMobileTabs(enabled bool) {
	nav := h.mobile.Get()
	if enabled {
		if !nav.enabled {
			// Wait for the first route. A notification can open a detail page directly.
			nav.hideTabBar = true
		}
		nav.enabled = true
	} else {
		nav = mobileNavigation{badgeCount: nav.badgeCount}
	}
	h.mobile.Set(nav)
	if enabled && h.send != nil {
		h.send("dex-native-mobile-tabs", true)
	}
}

func (h *workspaceHost) showTabBar(phase connectionPhase, keyboard core.Points) bool {
	if h.mobile == nil || phase != online || keyboard != 0 {
		return false
	}
	nav := h.mobile.Get()
	return nav.enabled && !nav.hideTabBar
}

func (h *workspaceHost) mobileTabBar(cx *core.Scope) mobile.TabBar {
	return mobile.TabBar{
		TestID: "workspace-tabs",
		ItemsFunc: func() []mobile.TabBarItem {
			var badge string
			if count := h.mobile.Get().badgeCount; count > 99 {
				badge = "99+"
			} else if count > 0 {
				badge = strconv.Itoa(count)
			}
			return []mobile.TabBarItem{
				{Title: locales.TabBots(cx), SVG: botsTabIcon},
				{Title: locales.TabBoard(cx), SVG: boardTabIcon, Badge: mobile.TabBadge{Text: badge}},
				{Title: locales.TabIntegrations(cx), SVG: integrationsTabIcon},
				{Title: locales.TabSettings(cx), SVG: settingsTabIcon},
			}
		},
		Selected: func() int { return h.mobile.Get().activeTab },
		OnChange: func(index int) {
			nav := h.mobile.Get()
			if nav.enabled && !nav.hideTabBar && h.send != nil && index >= 0 && index < mobileTabCount {
				h.send("dex-native-tab", mobileTabNames[index])
			}
		},
	}
}

func (h *workspaceHost) mobileBack(phase connectionPhase, restoreWorkspace func()) bool {
	if phase == switchWorkspace {
		restoreWorkspace()
		return true
	}
	if phase == online && h.mobile != nil && h.send != nil {
		nav := h.mobile.Get()
		if nav.enabled && nav.canGoBack {
			h.send("dex-native-back", true)
			return true
		}
	}
	return false
}

type sharedDraft struct {
	Text  string       `json:"text"`
	Files []sharedFile `json:"files,omitzero"`
}

type sharedFile struct {
	Name string `json:"name"`
	MIME string `json:"mime"`
	Data []byte `json:"data"`
}

func readSharedDraft(items []mobile.SharedItem) sharedDraft {
	var draft sharedDraft
	var text, skipped []string
	remaining := int64(maxShareBytes)
	for _, item := range items {
		if item.Text != "" {
			text = append(text, item.Text)
		}
		if item.Path == "" {
			continue
		}
		name := cmp.Or(item.Name, filepath.Base(item.Path))
		if len(draft.Files) < maxShareFiles {
			data, ok := readSharedFile(item.Path, remaining)
			remaining -= int64(len(data))
			if ok {
				draft.Files = append(draft.Files, sharedFile{Name: name, MIME: item.MIME, Data: data})
				continue
			}
		}
		skipped = append(skipped, name)
	}
	if len(skipped) != 0 {
		text = append(text, "Skipped files: "+strings.Join(skipped, ", ")+".")
	}
	draft.Text = strings.Join(text, "\n\n")
	return draft
}

func readSharedFile(path string, remaining int64) ([]byte, bool) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) //nolint:gosec // NSGo supplies a path to its private share cache.
	if err != nil {
		return nil, false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > remaining {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(file, remaining))
	if err != nil {
		return data, false
	}
	// NSGo gives us cache copies. Do not attach a partial file if a copy changes.
	after, err := file.Stat()
	return data, err == nil && int64(len(data)) == after.Size()
}

func playHostHaptic(cx *core.Scope, name string) {
	if platform := cx.Env().OS(); platform != core.OSIOS && platform != core.OSAndroid {
		return
	}
	var effect mobile.Haptic
	switch name {
	case "selection":
		effect = mobile.HapticSelection
	case "light":
		effect = mobile.HapticLight
	case "medium":
		effect = mobile.HapticMedium
	case "success":
		effect = mobile.HapticSuccess
	case "warning":
		effect = mobile.HapticWarning
	case "error":
		effect = mobile.HapticError
	default:
		return
	}
	mobile.PlayHaptic(cx, effect)
}

//go:build !js

package main

import (
	"encoding/json/v2"
	"net/url"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/updater"
	"github.com/vaayne/dex/apps/native/internal/webview"
)

const nativeSurfaceInitialPath = "/transcript/transcript-embed.html"

// webSurfacePane is only used when unifiedShell runs without a native surfaceBuilder (headless tests).
func webSurfacePane(_ *core.Scope, _ webSurfaceProps) core.Node {
	return core.View{TestID: "dex-web-surface-placeholder", Style: ui.FillRest}
}

func safeExternalURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// nativeSurfacePane mounts the single keep-alive DexWorkspaceWebView at
// /transcript/transcript-embed.html inside the unified NSGo shell, preserving
// 100% of DexShell/2 native OS services, inapp local bridge, isolated auth
// stores, TailRemote, Artifact preview, and file pickers.
func (s *workspaceShell) nativeSurfacePane(cx *core.Scope, props webSurfaceProps) core.Node {
	ready := core.NewSignal(cx, false)
	controller := new(webview.HostController)
	h := s.host
	h.reset()
	h.pane = controller

	var sentAppInfo bool
	var lastAppInfo nativeAppInfo
	var lastSentPath string
	var lastCommandSeq int
	var pendingCommand string

	reset := func() {
		ready.Set(false)
		s.webCanGoBack.Set(false)
		sentAppInfo = false
		lastAppInfo = nativeAppInfo{}
		lastSentPath = ""
		pendingCommand = ""
		if props.OnBotMeta != nil {
			props.OnBotMeta(botMeta{})
		}
		s.artifactViewer.close()
		if h.pane == controller {
			h.reset()
		}
	}

	cx.Cleanup(func() {
		if h.pane == controller {
			reset()
			h.pane = nil
			h.send = nil
			s.closeTailRemote = nil
			s.surfaceBack = nil
		}
	})

	controller.OnReset = reset
	controller.OnAuthRequired = s.authExpired

	publishGeometry := func() {
		controller.Send("dex-native-geometry", workspaceGeometry(cx, s.client.local != nil, controller.HTMLPreview))
	}

	syncSurfaceState := func(force bool) {
		if !ready.GetUntracked() {
			return
		}
		if props.Appearance != nil {
			controller.Send("dex-native-appearance", props.Appearance())
		}
		if props.ChatWidth != nil {
			width := props.ChatWidth()
			if width != "wide" {
				width = "centered"
			}
			controller.Send("dex-native-chat-width", width)
		}
		if props.Path != nil {
			if p := props.Path(); p != "" && (force || p != lastSentPath) {
				lastSentPath = p
				controller.Send("dex-native-navigate", p)
			}
		}
		if pendingCommand != "" {
			cmd := pendingCommand
			pendingCommand = ""
			controller.Send("dex-native-command", cmd)
		}
	}

	dispatch := func(raw string) {
		var surfaceMsg surfaceOutboundMessage
		var hostMsg hostMessage
		if json.Unmarshal([]byte(raw), &surfaceMsg) != nil {
			return
		}
		_ = json.Unmarshal([]byte(raw), &hostMsg)

		switch surfaceMsg.Op {
		case "ready":
			if !surfaceMsg.Embedded {
				return
			}
			wasReady := ready.GetUntracked()
			ready.Set(true)
			h.setReady(true)
			controller.Send("dex-native-oauth", true)
			if wasReady {
				publishGeometry()
			}
			syncSurfaceState(true)
		case "unready":
			reset()
		case "authRequired":
			s.authExpired()
		case "canGoBack":
			if ready.GetUntracked() {
				s.webCanGoBack.Set(surfaceMsg.CanGoBack)
			}
		case "navigate":
			if ready.GetUntracked() && props.OnNavigate != nil && surfaceMsg.Path != "" {
				props.OnNavigate(surfaceMsg.Path)
			}
		case "openExternal":
			if ready.GetUntracked() && safeExternalURL(surfaceMsg.URL) {
				if props.OnExternal != nil {
					props.OnExternal(surfaceMsg.URL)
				} else {
					cx.OpenURL(surfaceMsg.URL, nil)
				}
			}
		case "shortcut":
			if ready.GetUntracked() && props.OnShortcut != nil && surfaceMsg.Action != "" {
				props.OnShortcut(surfaceMsg.Action)
			}
		case "appearance":
			if ready.GetUntracked() {
				for _, option := range appearances {
					if option.key == surfaceMsg.Value {
						s.setAppearance(option.value)
						break
					}
				}
			}
		case "chatWidth":
			if ready.GetUntracked() && props.OnChatWidth != nil && surfaceMsg.Value != "" {
				props.OnChatWidth(surfaceMsg.Value)
			}
		case "botMeta":
			if ready.GetUntracked() && props.OnBotMeta != nil {
				props.OnBotMeta(botMeta{
					BotID:             surfaceMsg.BotID,
					IsChat:            surfaceMsg.IsChat,
					IsMain:            surfaceMsg.IsMain,
					SessionID:         surfaceMsg.SessionID,
					TaskKey:           surfaceMsg.TaskKey,
					TaskTitle:         surfaceMsg.TaskTitle,
					DesktopAvailable:  surfaceMsg.DesktopAvailable,
					DesktopOpen:       surfaceMsg.DesktopOpen,
					DesktopRunnerName: surfaceMsg.DesktopRunnerName,
					AutomationFailed:  surfaceMsg.AutomationFailed,
					InstructionsDirty: surfaceMsg.InstructionsDirty,
				})
			}
		case "previewArtifact":
			if ready.GetUntracked() {
				s.previewArtifact(hostMsg.ArtifactID, hostMsg.Version)
			}
		case "saveArtifact":
			if ready.GetUntracked() && (validArtifactVersion(hostMsg.ArtifactID, hostMsg.Version) || (notificationSegment(hostMsg.BotID) && validArtifactName(hostMsg.Name))) {
				s.saveArtifact(hostMsg.BotID, hostMsg.ArtifactID, hostMsg.Version, hostMsg.Name)
			}
		case "checkAppUpdates":
			if ready.GetUntracked() && canCheckAppUpdates(cx) {
				updater.Check(cx)
			}
		case "mcpOAuth":
			if ready.GetUntracked() {
				h.startOAuth(cx, s.local, hostMsg)
			}
		case "notify":
			if ready.GetUntracked() && (h.nativeStore == nil || hostMsg.Kind == "notice") {
				s.notices.show(cx, h.target, hostMsg)
			}
		case "badge":
			if ready.GetUntracked() {
				h.setBadge(cx, s.notices, hostMsg.Count)
			}
		case "haptic":
			if ready.GetUntracked() {
				playHostHaptic(cx, hostMsg.Name)
			}
		case "revealArtifact", "quickLookArtifact":
			if ready.GetUntracked() {
				openDesktopArtifact(cx, h.target, s.local, hostMsg)
			}
		}
	}

	controller.OnMessage = func(raw string) {
		if h.pane != controller {
			return
		}
		dispatch(raw)
	}

	s.surfaceBack = func() {
		if h.pane == controller && ready.GetUntracked() {
			controller.Send("dex-native-back", true)
		}
	}

	client := s.client
	config := webview.Config{
		Origin:      client.origin,
		InitialPath: nativeSurfaceInitialPath,
		AuthToken:   client.token,
	}
	web := webview.View(cx, config, client.local, s.paneFailed, s.switchWorkspace, controller)
	h.send = controller.Send
	s.closeTailRemote = controller.CloseTailRemote

	cx.Effect(func() {
		if ready.Get() {
			publishGeometry()
		}
	})
	cx.Effect(func() {
		if props.Path == nil {
			return
		}
		p := props.Path()
		if ready.Get() && p != "" && p != lastSentPath {
			lastSentPath = p
			controller.Send("dex-native-navigate", p)
		}
	})
	cx.Effect(func() {
		app := s.appearance.Get()
		if ready.Get() {
			controller.Send("dex-native-appearance", appearanceKeyOf(app))
		}
	})
	cx.Effect(func() {
		if props.ChatWidth == nil {
			return
		}
		width := props.ChatWidth()
		if width != "wide" {
			width = "centered"
		}
		if ready.Get() {
			controller.Send("dex-native-chat-width", width)
		}
	})
	cx.Effect(func() {
		if props.Command == nil {
			return
		}
		cmd := props.Command()
		if cmd.Seq == 0 || cmd.Seq == lastCommandSeq || cmd.Name == "" {
			return
		}
		lastCommandSeq = cmd.Seq
		if ready.GetUntracked() {
			controller.Send("dex-native-command", cmd.Name)
		} else {
			pendingCommand = cmd.Name
		}
	})
	cx.Effect(func() {
		state := updater.Status(cx)
		if !ready.Get() {
			return
		}
		info := buildNativeAppInfo(core.App(), state)
		if info.Managed == "page" && info.Store == "" && cx.Env().OS() == core.OSIOS {
			info.Store = "App Store"
		}
		if sentAppInfo && nativeAppInfoEqual(lastAppInfo, info) {
			return
		}
		sentAppInfo = true
		lastAppInfo = info
		controller.Send("dex-native-app-info", info)
	})

	return web
}

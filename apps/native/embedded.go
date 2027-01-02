package main

import (
	"cmp"
	"encoding/json/v2"
	"math"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/updater"
	"github.com/vaayne/dex/apps/native/internal/webview"
	"github.com/vaayne/dex/apps/native/locales"
)

// Keep the flat inset and keyboard keys for clients that predate capabilities.
type hostCapabilitiesPayload struct {
	TrafficLightWidth      *core.Points `json:"trafficLightWidth,omitempty"`
	TitlebarHeight         *core.Points `json:"titlebarHeight,omitempty"`
	Top                    core.Points  `json:"top"`
	Right                  core.Points  `json:"right"`
	Bottom                 core.Points  `json:"bottom"`
	Left                   core.Points  `json:"left"`
	Keyboard               core.Points  `json:"keyboard"`
	Touch                  bool         `json:"touch"`
	DynamicType            float32      `json:"dynamicType"`
	RevealArtifact         bool         `json:"revealArtifact"`
	SameDeviceDesktop      bool         `json:"sameDeviceDesktop"`
	DirectDesktopExternal  bool         `json:"directDesktopExternal"`
	HTMLPreview            bool         `json:"htmlPreview"`
	ArtifactViewer         bool         `json:"artifactViewer"`
	SwitchWorkspace        bool         `json:"switchWorkspace"`
	LocalWorkspace         bool         `json:"localWorkspace"`
	EmbeddedDesktopViewer  bool         `json:"embeddedDesktopViewer"`
	TailRemoteRecall       bool         `json:"tailRemoteRecall"`
	NativeArtifactDownload bool         `json:"nativeArtifactDownload"`
	NativeOAuth            bool         `json:"nativeOAuth"`
}

func workspaceGeometry(cx *core.Scope, local, preview bool) hostCapabilitiesPayload {
	env := cx.Env()
	insets := env.SafeArea()
	macLocal := local && env.OS() == core.OSMacOS
	android := androidPlatform(cx)
	touch := touchPlatform(cx)
	geometry := hostCapabilitiesPayload{
		Top: insets.Top, Right: insets.Right, Bottom: insets.Bottom, Left: insets.Left,
		Keyboard: env.KeyboardHeight(), DynamicType: env.FontScale(), Touch: touch,
		RevealArtifact: macLocal, SameDeviceDesktop: macLocal,
		DirectDesktopExternal: android, HTMLPreview: preview, ArtifactViewer: artifactViewerSupported(cx),
		SwitchWorkspace: true, LocalWorkspace: local,
		EmbeddedDesktopViewer:  env.OS() == core.OSMacOS || env.OS() == core.OSIOS || android,
		TailRemoteRecall:       android || env.OS() == core.OSIOS,
		NativeArtifactDownload: true, NativeOAuth: true,
	}
	if env.OS() == core.OSMacOS {
		tb := desktop.TitleBar(cx)
		if tb.Top > 0 {
			geometry.TitlebarHeight = new(tb.Top)
		}
		if width := max(tb.Left, tb.Right); width > 0 {
			geometry.TrafficLightWidth = new(width)
		}
	}
	return geometry
}

type nativeAppInfo struct {
	Version   string `json:"version"`
	Build     string `json:"build,omitempty"`
	Platform  string `json:"platform,omitempty"`
	Managed   string `json:"managed"`
	Store     string `json:"store,omitempty"`
	Available string `json:"available,omitempty"`
	LastCheck int64  `json:"lastCheck,omitempty"`
	Phase     string `json:"phase,omitempty"`
	Progress  *int   `json:"progress,omitempty"`
}

func buildNativeAppInfo(app core.AppInfo, state updater.State) nativeAppInfo {
	info := nativeAppInfo{
		Version:   app.Version,
		Build:     app.Build,
		Managed:   updaterManagedName(state.Capability.Managed),
		Store:     state.Capability.Store,
		Available: state.Available.Version,
		Phase:     updaterPhaseName(state.Phase),
	}
	if !state.LastCheck.IsZero() {
		info.LastCheck = state.LastCheck.UnixMilli()
	}
	if state.Phase == updater.PhaseDownloading && state.Total > 0 {
		p := min(max(int(math.Round(state.Fraction()*100)), 0), 100)
		info.Progress = &p
	}
	return info
}

func updaterManagedName(m updater.Managed) string {
	return cmp.Or(map[updater.Managed]string{
		updater.ManagedSelf: "self", updater.ManagedPage: "page", updater.ManagedStore: "store",
		updater.ManagedDevelopment: "development", updater.ManagedChannel: "channel",
	}[m], "unavailable")
}

func updaterPhaseName(p updater.Phase) string {
	// Native owns the ready-to-install prompt.
	return cmp.Or(map[updater.Phase]string{
		updater.PhaseDownloading: "downloading", updater.PhaseInstalling: "installing",
	}[p], "idle")
}

func nativeAppInfoEqual(a, b nativeAppInfo) bool {
	if a.Progress != nil && b.Progress != nil && *a.Progress == *b.Progress {
		a.Progress = b.Progress
	}
	return a == b
}

func (s *workspaceShell) thinWebView(cx *core.Scope) core.Node {
	ready := core.NewSignal(cx, false)
	remote := s.client.local == nil
	incompatible := core.NewSignal(cx, false)
	var stopWarning func() bool
	clearWarning := func() {
		if stopWarning != nil {
			stopWarning()
			stopWarning = nil
		}
		incompatible.Set(false)
	}
	controller := new(webview.HostController)
	h := s.host
	h.reset()
	h.pane = controller
	var sentAppInfo bool
	var lastAppInfo nativeAppInfo
	reset := func() {
		clearWarning()
		ready.Set(false)
		s.webCanGoBack.Set(false)
		sentAppInfo = false
		lastAppInfo = nativeAppInfo{}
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
		} else {
			clearWarning()
		}
	})
	controller.OnReset = reset
	if remote {
		controller.OnFinished = func() {
			if ready.GetUntracked() || stopWarning != nil {
				return
			}
			stopWarning = cx.AfterFunc(2*time.Second, func() {
				stopWarning = nil
				if !ready.GetUntracked() {
					incompatible.Set(true)
				}
			})
		}
	}
	controller.OnAuthRequired = s.authExpired
	controller.OnStorageMode = s.onStorageMode
	publishGeometry := func() {
		controller.Send("dex-native-geometry", workspaceGeometry(cx, s.client.local != nil, controller.HTMLPreview))
	}
	dispatch := func(msg hostMessage) {
		switch msg.Op {
		case "ready":
			if !msg.Embedded {
				clearWarning()
				wasReady := ready.GetUntracked()
				ready.Set(true)
				h.setReady(true)
				controller.Send("dex-native-oauth", true)
				if wasReady {
					publishGeometry()
				}
			} else if remote && !ready.GetUntracked() {
				incompatible.Set(true)
			}
		case "canGoBack":
			if ready.GetUntracked() {
				s.webCanGoBack.Set(msg.CanGoBack)
			}
		case "previewArtifact":
			if ready.GetUntracked() {
				s.previewArtifact(msg.ArtifactID, msg.Version)
			}
		case "saveArtifact":
			if ready.GetUntracked() && (validArtifactVersion(msg.ArtifactID, msg.Version) || (notificationSegment(msg.BotID) && validArtifactName(msg.Name))) {
				s.saveArtifact(msg.BotID, msg.ArtifactID, msg.Version, msg.Name)
			}
		case "appearance":
			if ready.GetUntracked() {
				for _, option := range appearances {
					if option.key == msg.Value {
						s.setAppearance(option.value)
						break
					}
				}
			}
		case "checkAppUpdates":
			if ready.GetUntracked() && canCheckAppUpdates(cx) {
				updater.Check(cx)
			}
		case "authRequired":
			s.authExpired()
		case "unready":
			reset()
		case "mcpOAuth":
			if ready.GetUntracked() {
				h.startOAuth(cx, s.local, msg)
			}
		case "notify":
			if ready.GetUntracked() && (h.nativeStore == nil || msg.Kind == "notice") {
				s.notices.show(cx, h.target, msg)
			}
		case "badge":
			if ready.GetUntracked() {
				h.setBadge(cx, s.notices, msg.Count)
			}
		case "haptic":
			if ready.GetUntracked() {
				playHostHaptic(cx, msg.Name)
			}
		case "revealArtifact", "quickLookArtifact":
			if ready.GetUntracked() {
				openDesktopArtifact(cx, h.target, s.local, msg)
			}
		}
	}
	controller.OnMessage = func(raw string) {
		if h.pane != controller {
			return
		}
		var msg hostMessage
		if json.Unmarshal([]byte(raw), &msg) == nil {
			dispatch(msg)
		}
	}
	s.sendCommand = func(command string) {
		if h.pane != controller || !ready.GetUntracked() {
			return
		}
		if slices.Contains([]string{"settings", "new-session", "board", "search", "switcher", "toggle-sidebar", "toggle-session-rail", "new-bot", "quota"}, command) {
			controller.Send("dex-native-command", command)
		}
	}
	s.sendBack = func() {
		if h.pane == controller && ready.GetUntracked() {
			controller.Send("dex-native-back", true)
		}
	}
	client := s.client
	config := webview.Config{
		Origin:              client.origin,
		InitialPath:         "/",
		AuthToken:           client.token,
		AllowSharedFallback: s.allowSharedFallback,
	}
	web := webview.View(cx, config, client.local, s.paneFailed, s.switchWorkspace, controller)
	h.send = controller.Send
	cx.Effect(func() {
		if ready.Get() {
			publishGeometry()
		}
	})
	cx.Effect(func() {
		appearance := s.appearance.Get()
		if ready.Get() {
			for _, option := range appearances {
				if option.value == appearance {
					controller.Send("dex-native-appearance", option.key)
					break
				}
			}
		}
	})
	cx.Effect(func() {
		state := updater.Status(cx)
		if !ready.Get() {
			return
		}
		info := buildNativeAppInfo(core.App(), state)
		switch cx.Env().OS() {
		case core.OSMacOS:
			info.Platform = "macos"
		case core.OSIOS:
			info.Platform = "ios"
		case core.OSAndroid:
			info.Platform = "android"
		case core.OSWindows, core.OSLinux, core.OSWeb:
			info.Platform = ""
		}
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
	if !remote {
		return web
	}
	return core.Group{web, core.Show{When: incompatible.Get, Then: func(cx *core.Scope) core.Node {
		return core.View{
			TestID: "incompatible-server",
			Style: core.Style{
				Position: core.Absolute, Top: core.Pt(0), Right: core.Pt(0), Bottom: core.Pt(0), Left: core.Pt(0),
			},
			Children: []core.Node{
				webview.ShellView(cx, "incompatible-server-shell", func() string {
					return webview.MarshalShellState(nativeShellState{
						Surface:     "incompatible",
						Phase:       "online",
						Mac:         cx.Env().OS() == core.OSMacOS,
						NoticeTitle: locales.IncompatibleServer(cx),
						Appearance:  appearanceName(s.appearance.Get()),
					})
				}, func(raw string) {
					var msg nativeShellMessage
					if json.Unmarshal([]byte(raw), &msg) != nil {
						return
					}
					if msg.Op == "openSwitcher" {
						s.switchWorkspace()
					}
				}),
			},
		}
	}}}
}

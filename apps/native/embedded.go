package main

import (
	"encoding/json/v2"
	"math"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/updater"
	"github.com/recally-io/dex/apps/native/internal/webview"
	"github.com/recally-io/dex/apps/native/locales"
)

// Keep the flat inset and keyboard keys for clients that predate capabilities.
type hostGeometry struct {
	Top                   core.Points `json:"top"`
	Right                 core.Points `json:"right"`
	Bottom                core.Points `json:"bottom"`
	Left                  core.Points `json:"left"`
	Keyboard              core.Points `json:"keyboard"`
	Shell                 string      `json:"shell"`
	Navigation            string      `json:"navigation"`
	Touch                 bool        `json:"touch"`
	DynamicType           float32     `json:"dynamicType"`
	RevealArtifact        bool        `json:"revealArtifact"`
	SameDeviceDesktop     bool        `json:"sameDeviceDesktop"`
	DirectDesktopExternal bool        `json:"directDesktopExternal"`
	HTMLPreview           bool        `json:"htmlPreview"`
	ArtifactViewer        bool        `json:"artifactViewer"`
}

func workspaceGeometry(cx *core.Scope, local, preview bool) hostGeometry {
	env := cx.Env()
	insets := env.SafeArea()
	macLocal := local && env.OS() == core.OSMacOS
	android := env.OS() == core.OSAndroid
	g := hostGeometry{
		Top: insets.Top, Right: insets.Right, Bottom: insets.Bottom, Left: insets.Left,
		Keyboard: env.KeyboardHeight(), DynamicType: env.FontScale(), Touch: touchPlatform(cx),
		Shell: "mac", Navigation: "split", RevealArtifact: macLocal, SameDeviceDesktop: macLocal,
		DirectDesktopExternal: android, HTMLPreview: preview, ArtifactViewer: artifactViewerSupported(cx),
	}
	if g.Touch {
		tablet := env.Idiom() == core.IdiomTablet
		switch {
		case android && tablet:
			g.Shell = "androidTablet"
		case android:
			g.Shell = "androidPhone"
		case tablet:
			g.Shell = "ipad"
		default:
			g.Shell = "iphone"
		}
	}
	switch windowLayoutTier(env.Window()) {
	case tierMobile:
		g.Navigation = "drawer"
		if g.Touch {
			g.Navigation = "tabs"
		}
	case tierPad:
		if !g.Touch {
			g.Navigation = "rail"
		}
	case tierDesktop:
	}
	return g
}

type nativeAppInfo struct {
	Version   string `json:"version"`
	Build     string `json:"build,omitempty"`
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
	switch m {
	case updater.ManagedSelf:
		return "self"
	case updater.ManagedPage:
		return "page"
	case updater.ManagedStore:
		return "store"
	case updater.ManagedDevelopment:
		return "development"
	case updater.ManagedChannel:
		return "channel"
	case updater.ManagedUnavailable:
		return "unavailable"
	default:
		return "unavailable"
	}
}

func updaterPhaseName(p updater.Phase) string {
	switch p {
	// The native updater handles the ready-to-install prompt.
	case updater.PhaseIdle, updater.PhaseReady:
		return "idle"
	case updater.PhaseDownloading:
		return "downloading"
	case updater.PhaseInstalling:
		return "installing"
	default:
		return "idle"
	}
}

func nativeAppInfoEqual(a, b nativeAppInfo) bool {
	if a.Version != b.Version || a.Build != b.Build || a.Managed != b.Managed ||
		a.Store != b.Store || a.Available != b.Available || a.LastCheck != b.LastCheck || a.Phase != b.Phase {
		return false
	}
	if (a.Progress == nil) != (b.Progress == nil) {
		return false
	}
	return a.Progress == nil || *a.Progress == *b.Progress
}

func (s *workspaceShell) routePane(active func() nativeRoute) core.Node {
	var initial string
	return core.View{Style: ui.FillRest, Children: []core.Node{
		core.Show{When: func() bool {
			if initial == "" {
				if r := active(); r.isWeb() {
					initial = r.path()
				}
			}
			return initial != ""
		}, Then: func(cx *core.Scope) core.Node {
			return core.View{Style: ui.FillRest, StyleFunc: func() core.Style {
				if !active().isWeb() {
					return core.Style{Display: core.DisplayNone}
				}
				return core.Style{}
			}, Children: []core.Node{s.embedded(cx, active, initial)}}
		}},
		core.Show{When: func() bool { return active().kind == routeBots }, Then: s.bots},
		core.Show{When: func() bool { return active().kind == routeSessions }, Then: func(cx *core.Scope) core.Node {
			return s.sessions(cx, active)
		}},
	}}
}

func (s *workspaceShell) embedded(cx *core.Scope, active func() nativeRoute, initial string) core.Node {
	confirmedPath, pendingPath := "", initial
	ready := core.NewSignal(cx, false)
	warning := core.NewSignal(cx, false)
	controller := new(webview.HostController)
	h := s.host
	h.reset()
	h.pane = controller
	var (
		stopNotice  func() bool
		sentAppInfo bool
		lastAppInfo nativeAppInfo
	)
	clearSessionTitle := func() {
		s.chatSessionName.Set("")
		s.chatSessionMain.Set(nil)
		if s.chatSessionMeta != nil {
			s.chatSessionMeta.Set(chatHeaderMeta{})
		}
	}
	navigate := func(r nativeRoute) {
		path := r.path()
		if !r.isWeb() || path == "" || path == pendingPath || pendingPath == "" && path == confirmedPath {
			return
		}
		pendingPath = path
		clearSessionTitle()
		controller.Send("dex-native-navigate", path)
	}
	reset := func() {
		if stopNotice != nil {
			stopNotice()
			stopNotice = nil
		}
		warning.Set(false)
		ready.Set(false)
		s.quota.Set(nil)
		sentAppInfo = false
		lastAppInfo = nativeAppInfo{}
		confirmedPath, pendingPath = "", ""
		clearSessionTitle()
		s.toggleDesktop = nil
		s.webOverlayOpen.Set(false)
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
			h.onContext = nil
		}
	})
	controller.OnReset = reset
	controller.OnFinished = func() {
		if s.client.local == nil && !ready.GetUntracked() {
			if stopNotice != nil {
				stopNotice()
			}
			stopNotice = cx.AfterFunc(2*time.Second, func() { warning.Set(!ready.GetUntracked()) })
		}
	}
	controller.OnAuthRequired = s.authExpired
	dispatch := func(h *workspaceHost, msg hostMessage) {
		switch msg.Op {
		case "ready":
			if !msg.Embedded {
				if s.client.local == nil {
					warning.Set(true)
				}
				return
			}
			warning.Set(false)
			ready.Set(true)
			h.setReady(true)
			// Commit the latest destination before the new page reports its first route.
			navigate(active())
			controller.Send("dex-native-oauth", true)
			s.deliverShares()
		case "embeddedRoute":
			if !ready.GetUntracked() {
				return
			}
			r, ok := parseNativeRoute(msg.Route)
			// The mobile Settings tab is a Web route in the pane, not the native index kind.
			if ok && r.kind == routeSettingsIndex {
				r = workspaceWebRoute("/settings")
			}
			if !ok || !r.isWeb() {
				confirmedPath = ""
				return
			}
			// The parsed path canonicalizes legacy Artifacts links and query order,
			// just as native destinations are canonical before being sent to Web.
			confirmedPath = r.path()
			current := active()
			if pendingPath != "" {
				if confirmedPath == pendingPath {
					pendingPath = ""
				}
			} else if current.isWeb() && current.path() != confirmedPath {
				clearSessionTitle()
				s.syncWebRoute(r)
			}
			if s.quotaPending && pendingPath == "" && active().path() == confirmedPath {
				s.quotaPending = false
				controller.Send("dex-native-quota-open", true)
			}
		case "embeddedQuota":
			if r := active(); ready.GetUntracked() && r.isWeb() && pendingPath == "" && confirmedPath == r.path() && msg.Route == r.path() {
				s.quota.Set(msg.Quota)
			}
		case "quotaClosed":
			if s.quotaFocus != nil && active().isWeb() {
				s.quotaFocus.Focus()
			}
		case "embeddedTitle":
			if r := active(); ready.GetUntracked() && r.kind == routeChat && pendingPath == "" && msg.Route == r.path() {
				s.chatSessionName.Set(msg.Title)
				s.chatSessionMain.Set(msg.Main)
				if s.chatSessionMeta != nil {
					next := chatHeaderMetaFromMessage(msg)
					current := s.chatSessionMeta.GetUntracked()
					next.desktopAvailable = current.desktopAvailable
					next.desktopOpen = current.desktopOpen
					next.desktopRunnerName = current.desktopRunnerName
					s.chatSessionMeta.Set(next)
				}
			}
		case "embeddedDesktop":
			if r := active(); ready.GetUntracked() && r.kind == routeChat && pendingPath == "" && msg.Route == r.path() && s.chatSessionMeta != nil {
				meta := s.chatSessionMeta.GetUntracked()
				available := msg.DesktopAvailable != nil && *msg.DesktopAvailable
				meta.applyDesktop(available, msg.Open, msg.DesktopRunnerName)
				s.chatSessionMeta.Set(meta)
			}
		case "embeddedOverlay":
			if ready.GetUntracked() {
				s.webOverlayOpen.Set(msg.Open)
			}
		case "saveArtifact":
			if ready.GetUntracked() && active().isWeb() && (validArtifactVersion(msg.ArtifactID, msg.Version) || (notificationSegment(msg.BotID) && validArtifactName(msg.Name))) {
				s.saveArtifact(msg.BotID, msg.ArtifactID, msg.Version, msg.Name)
			}
		case "previewArtifact":
			if ready.GetUntracked() && pendingPath == "" && active().isWeb() && confirmedPath == active().path() {
				s.previewArtifact(msg.ArtifactID, msg.Version)
			}
		case "openNativeRoute":
			if r, ok := parseNativeRoute(msg.Route); ok && !r.isWeb() {
				s.open(r)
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
		case "chatWidth":
			if ready.GetUntracked() && s.setChatWidth != nil && (msg.Value == chatWidthCentered || msg.Value == chatWidthWide) {
				s.setChatWidth(msg.Value)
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
			// The embedded workspace already has a native badge feed.
			if ready.GetUntracked() && h.nativeStore == nil {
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
		if json.Unmarshal([]byte(raw), &msg) != nil {
			return
		}
		dispatch(h, msg)
	}
	s.toggleDesktop = func() {
		if h.pane == controller && ready.GetUntracked() {
			controller.Send("dex-native-desktop-toggle", true)
		}
	}
	client := s.client
	config := webview.Config{Origin: client.origin, InitialPath: initial, AuthToken: client.token, Embedded: true}
	web := webview.View(cx, config, client.local, s.paneFailed, s.switchWorkspace, controller)
	h.send = controller.Send
	publishGeometry := func() {
		geometry := workspaceGeometry(cx, client.local != nil, controller.HTMLPreview)
		if h.pane == controller && ready.GetUntracked() {
			controller.Send("dex-native-geometry", geometry)
		}
	}
	cx.Effect(publishGeometry)
	h.onContext = func(active bool) {
		controller.SetReady(active)
		if active {
			publishGeometry()
		}
	}
	// The title signals are set only by a matching embeddedTitle report. If the
	// warm canvas returns from All sessions, it still has that confirmed title.
	var visited nativeRoute
	cx.Effect(func() {
		r := active()
		main, title := s.chatSessionMain.Get(), s.chatSessionName.Get()
		if r != visited && (r.sessionID == 0 || r.kind != routeChat) {
			visited = nativeRoute{}
		}
		if r.kind != routeChat || r.sessionID == 0 || main == nil || *main || r.path() != confirmedPath {
			return
		}
		s.recents.record(recentVisit{sessionKey{r.botID, r.sessionID}, title, time.Now().UnixMilli()}, visited == r)
		visited = r
	})
	cx.Effect(func() {
		r := active()
		if ready.Get() {
			navigate(r)
			controller.Send("dex-native-canvas-visible", r.isWeb())
			controller.Send("dex-native-quota-visible", s.quotaVisibility())
			if r.isWeb() && s.quotaPending && pendingPath == "" {
				controller.Send("dex-native-quota-open", true)
				s.quotaPending = false
			}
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
		if s.chatWidth == nil {
			return
		}
		width := s.chatWidth.Get()
		if ready.Get() {
			controller.Send("dex-native-chat-width", width)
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
	return core.View{Style: ui.FillRest, Children: []core.Node{
		core.Show{When: warning.Get, Then: func(cx *core.Scope) core.Node {
			return core.Text{TestID: "embedded-upgrade", Content: locales.EmbeddedUpgrade(cx), Style: ui.TypeCaption.Merge(core.Style{Padding: core.Symmetric(8, 12)}), StyleFunc: ui.Colored(ui.ColorsOf(cx).Muted)}
		}},
		core.View{Style: ui.FillRest, StyleFunc: func() core.Style {
			if warning.Get() {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{}
		}, Children: []core.Node{web}},
	}}
}

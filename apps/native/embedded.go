package main

import (
	"cmp"
	"encoding/json/v2"
	"math"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/updater"
	"github.com/recally-io/dex/apps/native/internal/webview"
)

var navigationItems = []string{"bots", "board", "integrations", "settings", "sessions"}

type navigationModel struct {
	CurrentSessionID int64                `json:"currentSessionId,omitzero"`
	Items            []navigationItem     `json:"items"`
	Bots             []navigationBot      `json:"bots"`
	CurrentBotID     string               `json:"currentBotId,omitempty"`
	Artifacts        []navigationArtifact `json:"artifacts"`
	SessionGroups    []navigationGroup    `json:"sessionGroups"`
}
type navigationItem struct {
	ID    string `json:"id"`
	Badge int    `json:"badge,omitempty"`
}
type navigationBot struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Avatar           string   `json:"avatar,omitempty"`
	Unread           int      `json:"unread,omitempty"`
	Status           string   `json:"status,omitempty"`
	AutomationFailed bool     `json:"automationFailed,omitempty"`
	DraftDirty       bool     `json:"draftDirty,omitempty"`
	Actions          []string `json:"actions"`
}
type navigationArtifact struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Version   int    `json:"version"`
	BotID     string `json:"botId"`
	SessionID int64  `json:"sessionId"`
}
type navigationGroup struct {
	ID                 string              `json:"id"`
	Label              string              `json:"label"`
	CollapsedByDefault bool                `json:"collapsedByDefault"`
	Sessions           []navigationSession `json:"sessions"`
}
type navigationSession struct {
	SourceBotIDs []string `json:"sourceBotIds"`
	Kind         string   `json:"kind"`
	Actions      []string `json:"actions"`
	BotID        string   `json:"botId"`
	ID           int64    `json:"id"`
	Title        string   `json:"title"`
	State        string   `json:"state"`
	Unread       bool     `json:"unread"`
	ParentID     int64    `json:"parentId,omitzero"`
	ParentBotID  string   `json:"parentBotId,omitempty"`
	TaskKey      string   `json:"taskKey,omitempty"`
	UpdatedAt    int64    `json:"updatedAt,omitzero"`
}
type nativeAction struct {
	Action    string `json:"action"`
	BotID     string `json:"botId,omitempty"`
	SessionID int64  `json:"sessionId,omitzero"`
}

// Keep the flat inset and keyboard keys for clients that predate capabilities.
type hostCapabilitiesPayload struct {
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

func workspaceGeometry(cx *core.Scope, local, preview bool) hostCapabilitiesPayload {
	env := cx.Env()
	insets := env.SafeArea()
	macLocal := local && env.OS() == core.OSMacOS
	android := androidPlatform(cx)
	tier := windowLayoutTier(env.Window())
	shell, navigation := "mac", [...]string{tierMobile: "drawer", tierPad: "rail", tierDesktop: "split"}[tier]
	touch := touchPlatform(cx)
	if touch {
		phone, tablet := "iphone", "ipad"
		if android {
			phone, tablet = "androidPhone", "androidTablet"
		}
		shell = phone
		if env.Idiom() == core.IdiomTablet {
			shell = tablet
		}
		navigation = [...]string{tierMobile: "tabs", tierPad: "split", tierDesktop: "split"}[tier]
		if android && tier == tierPad {
			navigation = "rail"
		}
	}
	return hostCapabilitiesPayload{
		Top: insets.Top, Right: insets.Right, Bottom: insets.Bottom, Left: insets.Left,
		Keyboard: env.KeyboardHeight(), DynamicType: env.FontScale(), Touch: touch,
		Shell: shell, Navigation: navigation, RevealArtifact: macLocal, SameDeviceDesktop: macLocal,
		DirectDesktopExternal: android, HTMLPreview: preview, ArtifactViewer: artifactViewerSupported(cx),
	}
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

func (s *workspaceShell) routePane(active func() nativeRoute) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		_ = s.reload.Get()
		initial := "/board"
		cx.Untrack(func() {
			if r := active(); r.isWeb() && r.path() != "" {
				initial = r.path()
			}
		})
		return core.View{Style: ui.FillRest, Children: []core.Node{
			s.embedded(cx, active, initial),
			core.Show{When: func() bool { return active().kind == routeBots }, Then: s.bots},
			core.Show{When: func() bool { return active().kind == routeSessions }, Then: func(cx *core.Scope) core.Node {
				return s.sessions(cx, active)
			}},
		}}
	})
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
	// Native lists hide the pane. Keep its header until the Web route changes.
	clearChatHeader := func() {
		if model := s.navigation.GetUntracked(); model != nil && len(model.Artifacts) > 0 {
			cleared := *model
			cleared.Artifacts = nil
			s.navigation.Set(&cleared)
		}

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
		clearChatHeader()
		controller.Send("dex-native-navigate", path)
	}
	reset := func() {
		if stopNotice != nil {
			stopNotice()
			stopNotice = nil
		}
		warning.Set(false)
		s.navigation.Set(nil)
		s.awaitingWeb = false
		ready.Set(false)
		s.quota.Set(nil)
		sentAppInfo = false
		lastAppInfo = nativeAppInfo{}
		confirmedPath, pendingPath = "", ""
		clearChatHeader()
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
	warnIfMissing := func() {
		if stopNotice != nil {
			stopNotice()
		}
		stopNotice = cx.AfterFunc(2*time.Second, func() { warning.Set(s.navigation.GetUntracked() == nil) })
	}
	controller.OnReset = func() { reset(); warnIfMissing() }
	controller.OnFinished = warnIfMissing
	warnIfMissing()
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
			warnIfMissing()
			ready.Set(true)
			h.setReady(true)
			// Commit the latest destination before the new page reports its first route.
			navigate(active())
			controller.Send("dex-native-oauth", true)
			s.deliverShares()
		case "navigationModel":
			if ready.GetUntracked() && msg.Model != nil && msg.Model.Items != nil && msg.Model.Bots != nil && msg.Model.SessionGroups != nil && msg.Model.Artifacts != nil {
				warning.Set(false)
				s.navigation.Set(msg.Model)
			}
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
			switch {
			case pendingPath != "":
				if confirmedPath == pendingPath {
					pendingPath = ""
				}
			case !current.isWeb() && s.awaitingWeb && r.kind != routeChat:
				s.awaitingWeb = false
				s.open(r)
			case current.isWeb() && current.path() != confirmedPath:
				clearChatHeader()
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
			r, ok := parseNativeRoute(msg.Route)
			fromList := active().kind == routeBots || active().kind == routeSessions
			if ok && (!r.isWeb() || (r.kind == routeChat && fromList && ready.GetUntracked() && pendingPath == "" && confirmedPath != "")) {
				s.awaitingWeb = false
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
	config := webview.Config{Origin: client.origin, InitialPath: initial, AuthToken: client.token}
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
	return core.Group{
		core.Show{When: warning.Get, Then: func(cx *core.Scope) core.Node {
			return core.View{TestID: "embedded-upgrade", Style: core.Style{Padding: core.All(12)}, Children: []core.Node{
				core.Text{Content: "Navigation unavailable", Style: ui.TypeCaption, StyleFunc: ui.Colored(ui.ColorsOf(cx).Muted)},
				ui.Button{Text: "Reload", TestID: "reload-navigation", OnPress: s.reloadPane},
			}}
		}},
		core.Show{When: func() bool { return !warning.Get() && s.navigation.Get() == nil }, Then: botsLoadingSkeleton},
		core.View{Style: ui.FillRest, StyleFunc: func() core.Style {
			// A hidden native view may not be created until it has a frame.
			if !active().isWeb() && s.navigation.Get() == nil && !warning.Get() {
				return core.Style{Position: core.Absolute, Width: core.Pt(1), Height: core.Pt(1), Opacity: core.Alpha(0), PointerEvents: core.PointerEventsNone}
			}
			if warning.Get() || !active().isWeb() || active().path() == "" {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{}
		}, Children: []core.Node{web}},
	}
}

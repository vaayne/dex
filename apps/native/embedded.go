package main

import (
	"encoding/json/v2"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/internal/webview"
	"github.com/recally-io/dex/apps/native/locales"
)

func (s *workspaceShell) routePane(active func() nativeRoute, covered func() bool) core.Node {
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
			}, Children: []core.Node{s.embedded(cx, active, initial, covered)}}
		}},
		core.Show{When: func() bool { return !active().isWeb() }, Then: func(*core.Scope) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node { return s.page(cx, active()) })
		}},
	}}
}

func (s *workspaceShell) embedded(cx *core.Scope, active func() nativeRoute, initial string, covered func() bool) core.Node {
	confirmedPath, pendingPath := "", initial
	ready := core.NewSignal(cx, false)
	warning := core.NewSignal(cx, false)
	controller := new(webview.HostController)
	preview := embeddedPreview{controller: controller}
	os := cx.Env().OS()
	applePreview := (os == core.OSMacOS || os == core.OSIOS) && webview.SupportsHTMLPreview()
	clearPreview := func() {
		if preview.slot != "" {
			preview.reset()
			controller.Send("dex-native-html-preview-reset", nil)
		}
	}
	h := s.host
	h.reset()
	h.pane = controller
	var stopNotice func() bool
	clearSessionTitle := func() {
		s.chatSessionName.Set("")
		s.chatSessionMain.Set(nil)
	}
	navigate := func(r nativeRoute) {
		path := r.path()
		if !r.isWeb() || path == "" || path == pendingPath || pendingPath == "" && path == confirmedPath {
			return
		}
		clearPreview()
		pendingPath = path
		clearSessionTitle()
		controller.Send("dex-native-navigate", path)
	}
	reset := func() {
		clearPreview()
		preview.covered = false
		if stopNotice != nil {
			stopNotice()
			stopNotice = nil
		}
		warning.Set(false)
		ready.Set(false)
		confirmedPath, pendingPath = "", ""
		clearSessionTitle()
		s.webOverlayOpen.Set(false)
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
	controller.OnReset = func() {
		reset()
		preview.sequence = 0
	}
	controller.OnPreviewFailure = func() {
		if preview.slot != "" {
			controller.Send("dex-native-html-preview-failed", preview.slot)
		}
	}
	controller.OnFinished = func() {
		if s.client.local == nil && !ready.GetUntracked() {
			if stopNotice != nil {
				stopNotice()
			}
			stopNotice = cx.AfterFunc(2*time.Second, func() { warning.Set(!ready.GetUntracked()) })
		}
	}
	controller.OnAuthRequired = s.authExpired
	controller.OnMessage = func(raw string) {
		if h.pane != controller {
			return
		}
		var msg hostMessage
		if json.Unmarshal([]byte(raw), &msg) != nil {
			return
		}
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
			if applePreview {
				controller.Send("dex-native-html-preview", true)
			}
			s.deliverShares()
		case "embeddedRoute":
			r, ok := parseNativeRoute(msg.Route)
			if !ready.GetUntracked() || !ok || !r.isWeb() {
				return
			}
			if confirmedPath != r.path() {
				clearPreview()
			}
			confirmedPath = r.path()
			if pendingPath != "" {
				if confirmedPath == pendingPath {
					pendingPath = ""
				}
				return
			}
			if current := active(); current.isWeb() && current.path() != confirmedPath {
				clearSessionTitle()
				s.syncWebRoute(r)
			}
		case "embeddedTitle":
			if r := active(); ready.GetUntracked() && r.kind == routeChat && pendingPath == "" && msg.Route == r.path() {
				s.chatSessionName.Set(msg.Title)
				s.chatSessionMain.Set(msg.Main)
			}
		case "embeddedOverlay":
			if ready.GetUntracked() {
				s.webOverlayOpen.Set(msg.Open)
				preview.covered = msg.Open || msg.PreviewCovered
				preview.send(nil)
			}
		case "artifactPreview":
			r := active()
			if applePreview && ready.GetUntracked() && r.kind == routeChat && pendingPath == "" && confirmedPath == r.path() {
				preview.update(cx, s.client, msg)
			}
		case "closeArtifactPreview":
			if msg.Slot == preview.slot {
				preview.reset()
			}
		case "saveArtifact":
			if ready.GetUntracked() && active().isWeb() && (validArtifactVersion(msg.ArtifactID, msg.Version) || (notificationSegment(msg.BotID) && validArtifactName(msg.Name))) {
				s.saveArtifact(msg.BotID, msg.ArtifactID, msg.Version, msg.Name)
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
		case "authRequired":
			s.authExpired()
		case "unready":
			reset()
		case "mcpOAuth", "haptic", "notify", "revealArtifact", "quickLookArtifact":
			if ready.GetUntracked() {
				h.receive(cx, s.local, s.notices, raw)
			}
		}
	}
	web := webview.View(cx, webview.Config{Origin: s.client.origin, InitialPath: initial, AuthToken: s.client.token, Embedded: true}, s.client.local, s.paneFailed, s.switchWorkspace, controller)
	h.send = controller.Send
	h.onContext = controller.SetReady
	cx.Effect(func() {
		next := covered()
		if preview.nativeCovered != next {
			preview.nativeCovered = next
			preview.send(nil)
		}
	})
	cx.Effect(func() {
		if ready.Get() {
			r := active()
			if !r.isWeb() {
				clearPreview()
			}
			navigate(r)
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

package main

import (
	"context"
	"encoding/json/v2"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/internal/webview"
	"github.com/recally-io/dex/apps/native/locales"
)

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
		core.Show{When: func() bool { return active().kind == routeSessions }, Then: func(cx *core.Scope) core.Node {
			return s.sessions(cx, active)
		}},
	}}
}

func (s *workspaceShell) embedded(cx *core.Scope, active func() nativeRoute, initial string) core.Node {
	confirmedPath, pendingPath := "", initial
	var confirmedHref string
	previewRoute := core.NewSignal(cx, "")
	ready := core.NewSignal(cx, false)
	warning := core.NewSignal(cx, false)
	controller := new(webview.HostController)
	h := s.host
	h.reset()
	h.pane = controller
	var stopNotice func() bool
	clearSessionTitle := func() {
		s.chatSessionName.Set("")
		s.chatSessionMain.Set(nil)
	}
	setPreviewRoute := func(href string) {
		if href == previewRoute.GetUntracked() {
			return
		}
		// The Apple view receives this property before the queued Web event,
		// so a changed route revokes previous permits before React can rearm.
		previewRoute.Set(href)
		var detail any
		if href != "" {
			detail = href
		}
		controller.Send("dex-native-artifact-preview-route", detail)
	}
	syncPreviewRoute := func(r nativeRoute) {
		if ready.GetUntracked() && !warning.GetUntracked() && pendingPath == "" && r.path() == confirmedPath && (r.kind == routeChat || r.isArtifacts()) {
			setPreviewRoute(confirmedHref)
		} else {
			setPreviewRoute("")
		}
	}
	navigate := func(r nativeRoute) {
		path := r.path()
		if !r.isWeb() || path == "" || path == pendingPath || pendingPath == "" && path == confirmedPath {
			return
		}
		setPreviewRoute("")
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
		confirmedPath, confirmedHref, pendingPath = "", "", ""
		setPreviewRoute("")
		clearSessionTitle()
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
					setPreviewRoute("")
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
			if !ok || !r.isWeb() {
				confirmedPath, confirmedHref = "", ""
				setPreviewRoute("")
				return
			}
			// The parsed path canonicalizes legacy Artifacts links and query order,
			// just as native destinations are canonical before being sent to Web.
			confirmedPath, confirmedHref = r.path(), msg.Route
			current := active()
			if pendingPath != "" {
				if confirmedPath == pendingPath {
					pendingPath = ""
				}
			} else if current.isWeb() && current.path() != confirmedPath {
				setPreviewRoute("")
				clearSessionTitle()
				s.syncWebRoute(r)
				current = r
			}
			syncPreviewRoute(current)
		case "embeddedTitle":
			if r := active(); ready.GetUntracked() && r.kind == routeChat && pendingPath == "" && msg.Route == r.path() {
				s.chatSessionName.Set(msg.Title)
				s.chatSessionMain.Set(msg.Main)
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
			if preview := previewRoute.GetUntracked(); preview != "" && preview == confirmedHref && active().path() == confirmedPath {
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
	client := s.client
	config := webview.Config{Origin: client.origin, InitialPath: initial, AuthToken: client.token, Embedded: true,
		ArtifactPreviewRoute: previewRoute.Get,
		DownloadArtifact: func(ctx context.Context, artifactID string, version int, maxBytes int64) ([]byte, string, error) {
			data, contentType, _, err := client.DownloadArtifactLimited(ctx, "", artifactID, version, "", maxBytes)
			return data, contentType, err
		},
	}
	web := webview.View(cx, config, client.local, s.paneFailed, s.switchWorkspace, controller)
	h.send = controller.Send
	h.onContext = controller.SetReady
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
		}
		syncPreviewRoute(r)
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

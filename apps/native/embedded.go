package main

import (
	"encoding/json/v2"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/internal/webview"
	"github.com/recally-io/dex/apps/native/locales"
)

func (s *workspaceShell) routePane(route func() nativeRoute, visible func() bool) core.Node {
	return core.Show{When: func() bool { return visible() && route().isWeb() }, Then: func(cx *core.Scope) core.Node { return s.embedded(cx, route) },
		Else: func(*core.Scope) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				r := route()
				if !visible() || r.isWeb() {
					return nil
				}
				return s.page(cx, r)
			})
		},
	}
}

func (s *workspaceShell) embedded(cx *core.Scope, route func() nativeRoute) core.Node {
	initial := core.Untracked(cx, route).webPath
	lastPath := initial
	lastSelection := s.webSelection.GetUntracked()
	ready := core.NewSignal(cx, false)
	warning := core.NewSignal(cx, false)
	controller := new(webview.HostController)
	h := s.host
	h.reset()
	h.pane = controller
	var stopNotice func() bool
	reset := func() {
		if stopNotice != nil {
			stopNotice()
			stopNotice = nil
		}
		warning.Set(false)
		ready.Set(false)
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
				}
				return
			}
			warning.Set(false)
			ready.Set(true)
			h.setReady(true)
			controller.Send("dex-native-oauth", true)
			h.route = ""
		case "openNativeRoute":
			if r, ok := parseNativeRoute(msg.Route); ok && !r.isWeb() {
				s.open(r)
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
		path, selection := route().webPath, s.webSelection.Get()
		if ready.Get() && path != "" && (path != lastPath || selection != lastSelection) {
			controller.Send("dex-native-navigate", path)
			lastPath, lastSelection = path, selection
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
	return core.View{Style: ui.FillRest, Children: []core.Node{
		core.Show{When: warning.Get, Then: func(cx *core.Scope) core.Node {
			return core.Text{TestID: "embedded-upgrade", Content: locales.EmbeddedUpgrade(cx), Style: ui.TypeCaption.Merge(core.Style{Padding: core.Symmetric(8, 12)}), StyleFunc: ui.Colored(ui.ColorsOf(cx).Muted)}
		}},
		web,
	}}
}

package main

import (
	"encoding/json/v2"
	"net/url"
	"strconv"
	"time"
	"uuid"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/vaayne/dex/apps/native/internal/webview"
	"github.com/vaayne/dex/apps/native/locales"
	"github.com/vaayne/dex/internal/task"
)

type quickAskWorkspace struct {
	mountID       uint64
	client        *workspaceClient
	needsAuth     bool
	onAuthExpired func()
}

// openMainDestination validates a structured Quick Ask handoff and converts it
// into an internal workspace route + optional one-shot session draft.
func openMainDestination(msg hostMessage) (string, *sessionDraftEvent, bool) {
	switch msg.Kind {
	case "board":
		return "/board", nil, true
	case "bot":
		if !notificationSegment(msg.BotID) {
			return "", nil, false
		}
		return "/b/" + msg.BotID, nil, true
	case "session":
		if !notificationSegment(msg.BotID) || msg.SessionID <= 0 {
			return "", nil, false
		}
		route := "/b/" + msg.BotID + "/s/" + strconv.FormatInt(msg.SessionID, 10)
		var draft *sessionDraftEvent
		if msg.Draft != "" {
			draft = &sessionDraftEvent{BotID: msg.BotID, SessionID: msg.SessionID, Draft: msg.Draft}
		}
		return route, draft, true
	case "task":
		if _, ok := task.ParseKey(msg.TaskKey); !ok {
			return "", nil, false
		}
		return "/board/" + msg.TaskKey, nil, true
	case "artifact":
		if _, err := uuid.Parse(msg.ArtifactID); err != nil {
			return "", nil, false
		}
		q := url.Values{"artifact": {msg.ArtifactID}}
		if msg.Version > 0 {
			q.Set("version", strconv.Itoa(msg.Version))
		}
		return "/artifacts?" + q.Encode(), nil, true
	case "providers":
		return "/settings/providers", nil, true
	case "runners":
		return "/settings/runners", nil, true
	case "bot-settings":
		if !notificationSegment(msg.BotID) {
			return "", nil, false
		}
		if msg.Section != "" && msg.Section != "channels" {
			return "", nil, false
		}
		route := "/b/" + msg.BotID + "/bot"
		if msg.Section == "channels" {
			route += "#channels"
		}
		return route, nil, true
	case "sessions":
		if !notificationSegment(msg.BotID) {
			return "", nil, false
		}
		return "/board?bot=" + url.QueryEscape(msg.BotID), nil, true
	default:
		return "", nil, false
	}
}

type quickAskHandlers struct {
	showWindow      func()
	openMainTarget  func(mountID uint64, route string, draft *sessionDraftEvent)
	saveArtifact    func(mountID uint64, msg hostMessage)
	previewArtifact func(mountID uint64, artifactID string, version int)
}

func openQuickAsk(
	cx *core.Scope,
	workspace func() quickAskWorkspace,
	appearance *core.Signal[core.Appearance],
	handlers quickAskHandlers,
) *desktop.Window {
	return desktop.OpenPanel(cx, desktop.PanelOptions{Width: 520, Height: 480, HideOnBlur: true}, func(panelCX *core.Scope) core.Node {
		w := panelCX.CurrentWindow()
		hide := func() { w.Hide() }
		panelCX.OnKeyWith("mod+w", core.KeyOptions{When: core.KeyAlways}, hide)
		w.OnClosing(panelCX, func(c *core.WindowClosing) {
			c.Cancel()
			w.Hide()
		})
		openMainOnly := func() {
			if handlers.showWindow != nil {
				handlers.showWindow()
			}
			w.Hide()
		}
		return core.View{
			Style: core.Style{FlexGrow: 1},
			Children: []core.Node{
				core.Dynamic(func(view *core.Scope) core.Node {
					state := workspace()
					if state.client == nil {
						view.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, hide)
						return webview.ShellView(view, "quick-ask-notice", func() string {
							notice := nativeShellState{
								Surface:    "quick-ask-notice",
								Phase:      "edit",
								Mac:        true,
								Appearance: appearanceName(appearance.Get()),
							}
							if state.needsAuth {
								notice.NoticeTitle = locales.QuickAskAuthTitle(view)
							} else {
								notice.NoticeTitle = locales.QuickAskOfflineTitle(view)
							}
							return webview.MarshalShellState(notice)
						}, func(raw string) {
							var msg nativeShellMessage
							if json.Unmarshal([]byte(raw), &msg) != nil {
								return
							}
							switch msg.Op {
							case "openMain":
								openMainOnly()
							case "hideQuickAsk":
								hide()
							}
						})
					}

					mountID := state.mountID
					client := state.client
					active := func() bool {
						cur := workspace()
						return cur.client != nil && cur.mountID == mountID
					}

					ready := core.NewSignal(view, false)
					incompatible := core.NewSignal(view, false)
					var stopTimer func() bool
					clearTimer := func() {
						if stopTimer != nil {
							stopTimer()
							stopTimer = nil
						}
						incompatible.Set(false)
					}
					view.Cleanup(clearTimer)

					controller := new(webview.HostController)
					controller.OnReset = func() {
						if !active() {
							return
						}
						clearTimer()
						ready.Set(false)
					}
					controller.OnFinished = func() {
						if !active() || ready.GetUntracked() || stopTimer != nil {
							return
						}
						stopTimer = view.AfterFunc(2*time.Second, func() {
							stopTimer = nil
							if active() && !ready.GetUntracked() {
								incompatible.Set(true)
							}
						})
					}
					controller.OnAuthRequired = func() {
						if active() && state.onAuthExpired != nil {
							state.onAuthExpired()
						}
					}
					controller.OnMessage = func(raw string) {
						if !active() {
							return
						}
						var msg hostMessage
						if json.Unmarshal([]byte(raw), &msg) != nil {
							return
						}
						switch msg.Op {
						case "ready":
							// Only accept servers that explicitly implement the Quick Ask surface.
							if msg.Surface == "quick-ask" && !msg.Embedded {
								clearTimer()
								ready.Set(true)
								controller.Send("dex-native-quick-ask-visible", w.Visible())
								controller.Send("dex-native-appearance", appearanceName(appearance.GetUntracked()))
							} else if !ready.GetUntracked() {
								incompatible.Set(true)
							}
						case "unready":
							ready.Set(false)
						case "authRequired":
							if state.onAuthExpired != nil {
								state.onAuthExpired()
							}
						case "hideQuickAsk":
							hide()
						case "openMain":
							if route, draft, ok := openMainDestination(msg); ok {
								if handlers.showWindow != nil {
									handlers.showWindow()
								}
								hide()
								if handlers.openMainTarget != nil {
									handlers.openMainTarget(mountID, route, draft)
								}
							}
						case "saveArtifact":
							if ready.GetUntracked() && (validArtifactVersion(msg.ArtifactID, msg.Version) || (notificationSegment(msg.BotID) && validArtifactName(msg.Name))) {
								if handlers.saveArtifact != nil {
									if handlers.showWindow != nil {
										handlers.showWindow()
									}
									hide()
									handlers.saveArtifact(mountID, msg)
								}
							}
						case "previewArtifact":
							if ready.GetUntracked() && validArtifactVersion(msg.ArtifactID, msg.Version) {
								if handlers.previewArtifact != nil {
									if handlers.showWindow != nil {
										handlers.showWindow()
									}
									hide()
									handlers.previewArtifact(mountID, msg.ArtifactID, msg.Version)
								}
							}
						case "appearance":
							// Appearance is owned by the main workspace window.
						case "notify", "badge", "canGoBack", "tailRemote", "tailRemoteExternal":
							// Explicitly suppressed on Quick Ask to avoid duplicating Main window side effects.
						}
					}

					// Keep the WebView mounted while hidden so drafts and retry state survive.
					view.Effect(func() {
						visible := w.Visible()
						if ready.Get() {
							controller.Send("dex-native-quick-ask-visible", visible)
						}
					})
					view.Effect(func() {
						key := appearanceName(appearance.Get())
						if ready.Get() {
							controller.Send("dex-native-appearance", key)
						}
					})

					config := webview.Config{
						Origin:        client.origin,
						InitialPath:   "/quick-ask",
						AuthToken:     client.token,
						DisableViewer: true,
					}
					web := webview.View(view, config, client.local, func() {
						if active() {
							incompatible.Set(true)
						}
					}, openMainOnly, controller)
					return core.Group{
						web,
						core.Show{When: incompatible.Get, Then: func(noticeView *core.Scope) core.Node {
							return core.View{
								TestID: "quick-ask-incompatible",
								Style: core.Style{
									Position: core.Absolute, Top: core.Pt(0), Right: core.Pt(0), Bottom: core.Pt(0), Left: core.Pt(0),
								},
								Children: []core.Node{
									webview.ShellView(noticeView, "quick-ask-incompatible-shell", func() string {
										return webview.MarshalShellState(nativeShellState{
											Surface:    "quick-ask-incompatible",
											Phase:      "online",
											Mac:        true,
											Appearance: appearanceName(appearance.Get()),
										})
									}, func(raw string) {
										var msg nativeShellMessage
										if json.Unmarshal([]byte(raw), &msg) != nil {
											return
										}
										switch msg.Op {
										case "openMain":
											openMainOnly()
										case "hideQuickAsk":
											hide()
										}
									}),
								},
							}
						}},
					}
				}),
			},
		}
	})
}

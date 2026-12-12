// Package webview hosts the Dex workspace in a native view.
package webview

import (
	"encoding/json/v2"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync/atomic"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/recally-io/dex/apps/native/internal/bridge"
	"github.com/recally-io/dex/apps/native/locales"
)

const dexWebComponent = "DexWorkspaceWebView"

// LocalTarget identifies the local workspace in the saved workspace selection.
const LocalTarget = "local"

// SettingsURL opens the app's workspace settings.
const SettingsURL = "dex-workspace://settings"

// HostController connects the mounted workspace to native OS services.
type HostController struct {
	Send           func(name string, detail any)
	SetReady       func(bool)
	OnMessage      func(string)
	OnReset        func()
	OnFinished     func()
	OnAuthRequired func()
}

type Config struct {
	Origin           string           `json:"origin"`
	InitialPath      string           `json:"path"`
	AuthToken        string           `json:"token"`
	Embedded         bool             `json:"embedded"`
	DownloadArtifact ArtifactDownload `json:"-"`
	// ArtifactPreviewRoute is the shell's confirmed visible href. An empty
	// route denies Apple inline preview, independently of the DOM state.
	ArtifactPreviewRoute func() string `json:"-"`
	artifactRoute        *atomic.Pointer[artifactPreviewRoute]
}

// A freshly allocated route identifies one grant, not just one URL. Returning
// to the same href must not revalidate permits from an earlier visit.
type artifactPreviewRoute struct {
	href   string
	serial uint64 // Forces a mount update even when coalesced props return to the same href.
}

func validInitialPath(raw string) bool {
	u, err := url.ParseRequestURI(raw)
	return err == nil && strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") && !strings.ContainsAny(raw, "\\#") && !u.IsAbs() && u.Host == ""
}

//nolint:gosec // G124: This checks syntax only. The platform sets Secure when writing the HTTPS cookie.
func (c Config) valid() bool {
	return validInitialPath(c.InitialPath) && (c.AuthToken == "" ||
		(c.Origin != LocalTarget && (&http.Cookie{Name: "dex_session", Value: c.AuthToken}).Valid() == nil))
}

// mobileGeometry reports native measurements, not space for CSS to reserve.
type mobileGeometry struct {
	Top      core.Points `json:"top"`
	Right    core.Points `json:"right"`
	Bottom   core.Points `json:"bottom"`
	Left     core.Points `json:"left"`
	Keyboard core.Points `json:"keyboard"`
}

// View opens a workspace. Only LocalTarget uses the local handler.
func View(cx *core.Scope, config Config, handler http.Handler, onFailure, onSettings func(), host *HostController) core.Node {
	origin := config.Origin
	if !config.valid() {
		cx.Post(onFailure)
		return nil
	}
	config.artifactRoute = new(atomic.Pointer[artifactPreviewRoute])
	// Apple components are in-process and receive the immutable configuration
	// by identity, including the callback. Android receives only JSON data.
	var viewConfig any = &config
	if runtime.GOOS != "darwin" && runtime.GOOS != "ios" {
		encoded, err := json.Marshal(config)
		if err != nil {
			cx.Post(onFailure)
			return nil
		}
		viewConfig = string(encoded)
	}
	active, alert := true, false
	cx.Cleanup(func() {
		active = false
		config.artifactRoute.Store(nil)
	})
	ref := new(core.Ref)
	host.Send = func(name string, detail any) {
		if !active {
			return
		}
		raw, err := json.Marshal(struct {
			Name   string `json:"name"`
			Detail any    `json:"detail"`
		}{name, detail})
		if err == nil {
			ref.Command("hostEvent", string(raw))
		}
	}
	mac := cx.Env().OS() == core.OSMacOS
	mobile := cx.Env().OS() == core.OSIOS || cx.Env().OS() == core.OSAndroid
	var focused *bool
	var ready bool
	publishFocus := func() {
		if ready && mac {
			host.Send("dex-native-window-focus", focused)
		}
	}
	publishGeometry := func() {
		// Track both signals even while the Shell is unready.
		insets, keyboard := cx.Env().SafeArea(), cx.Env().KeyboardHeight()
		if ready {
			host.Send("dex-native-geometry", mobileGeometry{insets.Top, insets.Right, insets.Bottom, insets.Left, keyboard})
		}
	}
	if mobile {
		cx.Effect(publishGeometry)
	}
	host.SetReady = func(next bool) {
		ready = next
		if ready {
			publishFocus()
			if mobile {
				publishGeometry()
			}
		}
	}
	var local *bridge.Bridge
	if origin == LocalTarget {
		local = bridge.New(handler)
	}
	ctx := cx.Context()
	send := func(command string, value any) {
		cx.Post(func() { ref.Command(command, value) })
	}
	staticProps := map[string]any{"config": viewConfig}
	var props func() map[string]any
	if config.ArtifactPreviewRoute != nil && (runtime.GOOS == "darwin" || runtime.GOOS == "ios") {
		staticProps = nil
		var serial uint64
		props = func() map[string]any {
			href := config.ArtifactPreviewRoute()
			if !validInitialPath(href) {
				href = ""
			}
			grant := config.artifactRoute.Load()
			if grant == nil || grant.href != href {
				serial++
				grant = &artifactPreviewRoute{href: href, serial: serial}
				config.artifactRoute.Store(grant)
			}
			// The immutable pointer is also checked by the Apple delegate so
			// old grants stop working as soon as the shell publishes a new one.
			return map[string]any{"config": viewConfig, "artifactPreviewRoute": grant}
		}
	}
	return core.Native{
		Component: dexWebComponent,
		Props:     staticProps,
		PropsFunc: props,
		Ref:       ref,
		TestID:    "dex-workspace",
		Style:     core.Style{FlexGrow: 1},
		OnEvent: func(event string, data any) {
			if !active {
				return
			}
			switch event {
			case "localMessage", "localStatic":
				if raw, ok := data.(string); ok && local != nil {
					local.HandleMessage(ctx, raw, event == "localStatic", send)
				}
				return
			case "hostMessage":
				if raw, ok := data.(string); ok {
					host.OnMessage(raw)
				}
				return
			case "hostReset":
				host.OnReset()
				return
			case "windowFocus":
				switch value := data.(type) {
				case bool:
					focused = new(value)
				case nil:
					focused = nil
				default:
					return
				}
				publishFocus()
				return
			case "openPanel":
				multiple, _ := data.(bool)
				cx.PickFiles(core.PickFilesOptions{Multiple: multiple}, func(files []core.File, err error) {
					if !active {
						return
					}
					paths := []string{}
					if err == nil {
						for _, file := range files {
							paths = append(paths, file.Path)
						}
					}
					raw, _ := json.Marshal(paths)
					send("openPanelResult", string(raw))
				})
				return
			case "finished":
				if host.OnFinished != nil {
					host.OnFinished()
				}
				return
			case "authRequired":
				if host.OnAuthRequired != nil {
					host.OnAuthRequired()
				}
				return
			case "failure":
				onFailure()
				return
			case "settings":
				onSettings()
				return
			}
			if alert {
				return
			}
			var title, message, target string
			switch event {
			case "external":
				link, ok := data.(string)
				if !ok {
					return
				}
				u, err := url.Parse(link)
				if err != nil {
					return
				}
				title, message, target = locales.NavExternalTitle(cx), locales.NavExternalMessage(cx, u.Host), link
			case "blocked":
				if local != nil {
					return
				}
				title, message, target = locales.NavBlockedTitle(cx), locales.NavBlockedMessage(cx), origin
			default:
				return
			}
			// An activated link is not proof of trusted input. Only the native
			// confirmation may open a URL. The browser gets no request headers.
			alert = true
			cx.ShowAlert(core.AlertConfig{
				Title: title, Message: message, Cancelable: true,
				Actions: []core.AlertAction{{Label: locales.NavCancel(cx)}, {Label: locales.NavOpenBrowser(cx)}},
			}, func(index int) {
				alert = false
				if active && index == 1 {
					cx.OpenURL(target, nil)
				}
			})
		},
	}
}

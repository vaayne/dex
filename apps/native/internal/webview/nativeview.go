// Package webview hosts the Dex workspace in a native view.
package webview

import (
	"encoding/json/v2"
	"net/http"
	"net/url"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/recally-io/dex/apps/native/internal/bridge"
	"github.com/recally-io/dex/apps/native/locales"
)

const dexWebComponent = "DexWorkspaceWebView"

// LocalTarget identifies the local workspace in the saved workspace selection.
const LocalTarget = "local"

// deviceMachineUA carries this device's hostname in the workspace user
// agent (macOS only) so the web UI can recognise a Runner desktop whose
// Viewer would run on the same machine that hosts TailRemote.
const deviceMachineUA = "DexDeviceMachine/"

func deviceMachineToken(hostname string) string {
	var token strings.Builder
	for _, r := range hostname {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			token.WriteRune(r)
		} else {
			token.WriteByte('-')
		}
		if token.Len() >= 253 {
			break
		}
	}
	name := strings.Trim(token.String(), "-.")
	if name == "" {
		return ""
	}
	return deviceMachineUA + name
}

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
	Origin      string `json:"origin"`
	InitialPath string `json:"path"`
	AuthToken   string `json:"token"`
	Embedded    bool   `json:"embedded"`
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
	encoded, err := json.Marshal(config)
	if err != nil {
		cx.Post(onFailure)
		return nil
	}
	active, alert := true, false
	cx.Cleanup(func() { active = false })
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
	return core.Native{
		Component: dexWebComponent,
		Props:     map[string]any{"config": string(encoded)},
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

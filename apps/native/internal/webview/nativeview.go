// Package webview hosts the Dex workspace in a native view.
package webview

import (
	"encoding/json/v2"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/vaayne/dex/apps/native/internal/bridge"
	"github.com/vaayne/dex/apps/native/locales"
)

const dexWebComponent = "DexWorkspaceWebView"

// LocalTarget identifies the local workspace in the saved workspace selection.
const LocalTarget = "local"

// deviceMachineUA carries this device's hostname in the workspace user
// agent (macOS only) so the web UI can recognise a Runner desktop whose
// Viewer would run on the same machine that hosts TailRemote.
const deviceMachineUA = "DexDeviceMachine/"

func appleWorkspaceAgent(platform string) string {
	if platform == "ios" {
		return "DexWorkspace/1 DexPlatform/iOS DexShell/2"
	}
	agent := "DexWorkspace/1 DexPlatform/macOS"
	if hostname, err := os.Hostname(); err == nil {
		if token := deviceMachineToken(hostname); token != "" {
			agent += " " + token
		}
	}
	return agent + " DexShell/2"
}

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
	HTMLPreview    bool
	Send           func(name string, detail any)
	SetReady       func(bool)
	OnMessage      func(string)
	OnReset        func()
	OnFinished     func()
	OnAuthRequired func()
	OnStorageMode  func(string)
}

type Config struct {
	Origin              string `json:"origin"`
	InitialPath         string `json:"path"`
	AuthToken           string `json:"token"`
	DisableViewer       bool   `json:"disableViewer,omitempty"`
	AllowSharedFallback bool   `json:"allowSharedFallback,omitempty"`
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
	configJSON := string(encoded)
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
	var focused *bool
	var ready bool
	publishFocus := func() {
		if ready && mac {
			host.Send("dex-native-window-focus", focused)
		}
	}
	host.SetReady = func(next bool) {
		ready = next
		publishFocus()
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
		PropsFunc: func() map[string]any { return map[string]any{"config": configJSON, "dark": cx.Dark()} },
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
			case "htmlPreview":
				host.HTMLPreview, _ = data.(bool)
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
				dexOpenPanel(cx, multiple, func() bool { return active }, send)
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
			case "storageMode":
				if mode, ok := data.(string); ok && host.OnStorageMode != nil {
					host.OnStorageMode(mode)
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

// dexOpenPanel lets an attachment input choose photos or files on iPhone and
// iPad, matching how iOS apps attach media. Desktops and Android already
// offer both through their file pickers.
func dexOpenPanel(cx *core.Scope, multiple bool, active func() bool, send func(string, any)) {
	finish := func(paths []string) {
		if !active() {
			return
		}
		if paths == nil {
			paths = []string{}
		}
		raw, _ := json.Marshal(paths)
		send("openPanelResult", string(raw))
	}
	pickFiles := func() {
		cx.PickFiles(core.PickFilesOptions{Multiple: multiple}, func(files []core.File, err error) {
			if !active() {
				return
			}
			paths := make([]string, 0, len(files))
			if err == nil {
				for _, file := range files {
					paths = append(paths, file.Path)
				}
			}
			finish(paths)
		})
	}
	if cx.Env().OS() != core.OSIOS {
		pickFiles()
		return
	}
	cx.ShowAlert(core.AlertConfig{
		Title:      locales.AttachTitle(cx),
		Sheet:      true,
		Cancelable: true,
		Actions: []core.AlertAction{
			{Label: locales.AttachPhotoLibrary(cx)},
			{Label: locales.AttachChooseFiles(cx)},
			{Label: locales.NavCancel(cx), Role: core.AlertCancel},
		},
	}, func(index int) {
		if !active() {
			return
		}
		if index != 0 && index != 1 {
			// Cancelling the sheet still answers WebKit so the input can open again.
			finish(nil)
			return
		}
		// The sheet is still dismissing inside its action handler. Presenting the
		// next UIKit picker onto it would lose the picker, so wait for the animation.
		cx.AfterFunc(400*time.Millisecond, func() {
			if !active() {
				return
			}
			switch index {
			case 0:
				cx.PickImages(core.PickOptions{Multiple: multiple}, func(files []core.PickedFile) {
					if !active() {
						return
					}
					finish(dexWritePickedImages(files))
				})
			case 1:
				pickFiles()
			}
		})
	})
}

// dexWritePickedImages turns photo-picker bytes into the file paths WebKit's
// input expects. The system photo picker has no file paths; WebKit reads these
// files after the result returns, so they outlive the callback briefly.
func dexWritePickedImages(files []core.PickedFile) []string {
	paths := []string{}
	if len(files) == 0 {
		return paths
	}
	dir, err := os.MkdirTemp("", "dex-picked-images-")
	if err != nil {
		return paths
	}
	used := make(map[string]bool, len(files))
	for index, file := range files {
		if len(file.Data) == 0 {
			continue
		}
		name := dexPickedImageName(file, index, used)
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, file.Data, 0o600); err != nil {
			continue
		}
		used[name] = true
		paths = append(paths, path)
	}
	if len(paths) == 0 {
		_ = os.RemoveAll(dir)
		return paths
	}
	time.AfterFunc(15*time.Minute, func() { _ = os.RemoveAll(dir) })
	return paths
}

func dexPickedImageName(file core.PickedFile, index int, used map[string]bool) string {
	name := ""
	clean := strings.TrimSpace(file.Name)
	if clean != "" {
		base := filepath.Base(clean)
		if base != "." && base != ".." && base != string(filepath.Separator) {
			name = base
		}
	}
	if name == "" {
		name = fmt.Sprintf("image-%d", index+1)
	}
	if filepath.Ext(name) == "" {
		if ext := dexImageExtension(file.MIME); ext != "" {
			name += ext
		}
	}
	if !used[name] {
		return name
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s-%d%s", stem, n, ext)
		if !used[candidate] {
			return candidate
		}
	}
}

func dexImageExtension(mimeType string) string {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	}
	exts, _ := mime.ExtensionsByType(mimeType)
	if len(exts) > 0 {
		return exts[0]
	}
	return ""
}

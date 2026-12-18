//go:build darwin && !tvos && !watchos

package webview

import (
	"encoding/json/v2"
	"net/url"
	"runtime"

	"github.com/ebitengine/purego/objc"
)

// Script callbacks run on the Apple main thread after the origin check.
// Keep the ephemeral session alive across views, separate from the Dex bridge.
var viewerStore objc.ID

func (w *dexAppleWebView) closeViewer() {
	if w.viewer != 0 {
		dexUnmountAppleWebView(w.viewer, 0)
		w.viewer = 0
	}
}

func (w *dexAppleWebView) viewerMessage(raw string) bool {
	var m struct {
		Op     string  `json:"op"`
		URL    string  `json:"url"`
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		Width  float64 `json:"width"`
		Height float64 `json:"height"`
	}
	if json.Unmarshal([]byte(raw), &m) != nil || m.Op != "tailRemote" {
		return false
	}
	if m.Width <= 0 || m.Height <= 0 {
		w.closeViewer()
		return true
	}
	if m.URL != "" {
		w.closeViewer()
		u, err := url.Parse(m.URL)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
			return true
		}
		address := dexClass("NSURL").Send(dexSel("URLWithString:"), dexNSString(m.URL))
		if address == 0 {
			return true
		}
		if viewerStore == 0 {
			viewerStore = dexClass("WKWebsiteDataStore").Send(dexSel("nonPersistentDataStore")).Send(dexSel("retain"))
		}
		config := dexClass("WKWebViewConfiguration").Send(dexSel("new"))
		defer config.Send(dexSel("release"))
		config.Send(dexSel("setWebsiteDataStore:"), viewerStore)
		config.Send(dexSel("setMediaTypesRequiringUserActionForPlayback:"), 0)
		if runtime.GOOS == "ios" {
			config.Send(dexSel("setAllowsInlineMediaPlayback:"), true)
		}
		w.viewer = dexClass("WKWebView").Send(dexSel("alloc")).Send(dexSel("initWithFrame:configuration:"), dexRect{}, config)
		w.view.Send(dexSel("addSubview:"), w.viewer)
		w.viewer.Send(dexSel("loadRequest:"), dexClass("NSURLRequest").Send(dexSel("requestWithURL:"), address))
	}
	if w.viewer != 0 {
		b := objc.Send[dexRect](w.view, dexSel("bounds"))
		if runtime.GOOS == "darwin" && !objc.Send[bool](w.view, dexSel("isFlipped")) {
			m.Y = 1 - m.Y - m.Height
		}
		w.viewer.Send(dexSel("setFrame:"), dexRect{X: b.X + b.Width*m.X, Y: b.Y + b.Height*m.Y, Width: b.Width * m.Width, Height: b.Height * m.Height})
	}
	return true
}

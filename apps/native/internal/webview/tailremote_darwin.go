//go:build darwin && !tvos && !watchos

package webview

import (
	"encoding/json/v2"
	"net/url"
	"runtime"

	"github.com/ebitengine/purego/objc"
)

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
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.EscapedPath() != "/") ||
			(u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "127.0.0.1")) {
			return true
		}
		address := dexClass("NSURL").Send(dexSel("URLWithString:"), dexNSString(m.URL))
		if address == 0 {
			return true
		}
		if w.viewerStore == 0 {
			w.viewerStore = dexClass("WKWebsiteDataStore").Send(dexSel("nonPersistentDataStore")).Send(dexSel("retain"))
		}
		config := dexClass("WKWebViewConfiguration").Send(dexSel("new"))
		defer config.Send(dexSel("release"))
		config.Send(dexSel("setWebsiteDataStore:"), w.viewerStore)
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

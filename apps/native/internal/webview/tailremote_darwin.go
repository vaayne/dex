//go:build darwin && !tvos && !watchos

package webview

import (
	"encoding/json/v2"
	"net"
	"net/url"
	"runtime"
	"strings"

	"github.com/ebitengine/purego/objc"
)

// validTailRemoteViewerURL accepts the bare Tailnet HTTPS origin and the
// official Direct token links (`/t/<token>` or a single `?token=`) on an
// IP-literal LAN/VPN host over HTTP. Anything else is refused before a
// Viewer is created.
func validTailRemoteViewerURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || strings.Contains(raw, "#") {
		return false
	}
	root := u.Path == "" || u.EscapedPath() == "/"
	switch u.Scheme {
	case "https":
		return root && u.RawQuery == ""
	case "http":
		if u.Hostname() == "127.0.0.1" {
			return root && u.RawQuery == ""
		}
		ip := net.ParseIP(u.Hostname())
		if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() ||
			ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
			return false
		}
		for _, prefix := range []string{"/t/", "/T/"} {
			if token, ok := strings.CutPrefix(u.EscapedPath(), prefix); ok {
				return u.RawQuery == "" && validViewerToken(token)
			}
		}
		if !root {
			return false
		}
		query, err := url.ParseQuery(u.RawQuery)
		return err == nil && len(query) == 1 && len(query["token"]) == 1 && validViewerToken(query["token"][0])
	default:
		return false
	}
}

func validViewerToken(token string) bool {
	if len(token) < 4 || len(token) > 128 {
		return false
	}
	for _, r := range token {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func dexTailRemoteRecall(self objc.ID, _ objc.SEL, _ objc.ID) {
	if w := dexWebViews[self]; w != nil && w.view != 0 {
		w.command("hostEvent", `{"name":"dex-native-tailremote-recall","detail":true}`)
	}
}

func (w *dexAppleWebView) closeViewerRecall() {
	if w.viewerRecall != 0 {
		w.viewerRecall.Send(dexSel("removeFromSuperview"))
		w.viewerRecall.Send(dexSel("release"))
		w.viewerRecall = 0
	}
}

func (w *dexAppleWebView) updateViewerRecall(frame dexRect, recall bool) {
	if runtime.GOOS != "ios" || !recall || w.viewer == 0 {
		w.closeViewerRecall()
		return
	}
	if w.viewerRecall == 0 {
		btn := dexClass("UIButton").Send(dexSel("buttonWithType:"), uintptr(0))
		btn.Send(dexSel("retain"))
		btn.Send(dexSel("setTitle:forState:"), dexNSString("⋯"), uintptr(0))
		fg := dexClass("UIColor").Send(dexSel("colorWithRed:green:blue:alpha:"), 1.0, 1.0, 1.0, 0.95)
		btn.Send(dexSel("setTitleColor:forState:"), fg, uintptr(0))
		bg := dexClass("UIColor").Send(dexSel("colorWithRed:green:blue:alpha:"), 0.12, 0.12, 0.12, 0.72)
		btn.Send(dexSel("setBackgroundColor:"), bg)
		layer := btn.Send(dexSel("layer"))
		layer.Send(dexSel("setCornerRadius:"), 22.0)
		layer.Send(dexSel("setMasksToBounds:"), true)
		btn.Send(dexSel("setAccessibilityLabel:"), dexNSString("Show desktop controls"))
		btn.Send(dexSel("addTarget:action:forControlEvents:"), w.delegate, dexSel("dexTailRemoteRecall:"), uintptr(1<<6))
		w.view.Send(dexSel("addSubview:"), btn)
		w.viewerRecall = btn
	}
	const btnW, btnH, inset = 44.0, 44.0, 8.0
	x := frame.X + frame.Width - btnW - inset
	if x < frame.X+inset {
		x = frame.X + inset
	}
	w.viewerRecall.Send(dexSel("setFrame:"), dexRect{X: x, Y: frame.Y + inset, Width: btnW, Height: btnH})
	w.view.Send(dexSel("bringSubviewToFront:"), w.viewerRecall)
}

func (w *dexAppleWebView) closeViewer() {
	w.closeViewerRecall()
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
		Recall bool    `json:"recall"`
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
		if !validTailRemoteViewerURL(m.URL) {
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
		frame := dexRect{X: b.X + b.Width*m.X, Y: b.Y + b.Height*m.Y, Width: b.Width * m.Width, Height: b.Height * m.Height}
		w.viewer.Send(dexSel("setFrame:"), frame)
		w.updateViewerRecall(frame, m.Recall)
	}
	return true
}

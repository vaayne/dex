//go:build darwin && !tvos && !watchos

package webview

import (
	"encoding/base64"
	"net/url"
	"runtime"
	"sync"
	"uuid"

	"github.com/ebitengine/purego/objc"
)

// SupportsHTMLPreview excludes iOS versions without the WebKit file picker veto.
func SupportsHTMLPreview() bool {
	if runtime.GOOS == "darwin" {
		return true
	}
	version := dexGoString(dexClass("UIDevice").Send(dexSel("currentDevice")).Send(dexSel("systemVersion")))
	return iosPreviewSupported(version)
}

type dexPreview struct {
	clip, view, delegate objc.ID
}

var dexPreviewDelegate = sync.OnceValues(func() (objc.Class, error) {
	return objc.RegisterClass("DexArtifactPreviewDelegate", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: dexSel("webView:decidePolicyForNavigationAction:decisionHandler:"), Fn: func(_ objc.ID, _ objc.SEL, _, action, decision objc.ID) {
			target := action.Send(dexSel("targetFrame"))
			raw := dexGoString(action.Send(dexSel("request")).Send(dexSel("URL")).Send(dexSel("absoluteString")))
			allow := false
			if target != 0 && !objc.Send[bool](action, dexSel("shouldPerformDownload")) {
				if objc.Send[bool](target, dexSel("isMainFrame")) {
					allow = raw == "about:blank" // the fixed shell, loaded without a base URL
				} else if u, err := url.Parse(raw); err == nil {
					allow = u.Scheme == "data" || u.Scheme == "https" || u.Scheme == "http" || raw == "about:blank"
				}
			}
			dexDecide(decision, allow)
		}},
		{Cmd: dexSel("webView:runOpenPanelWithParameters:initiatedByFrame:completionHandler:"), Fn: func(_ objc.ID, _ objc.SEL, _, _, _, completion objc.ID) {
			dexCompleteOpenPanel(completion, 0)
		}},
		{Cmd: dexSel("webView:requestMediaCapturePermissionForOrigin:initiatedByFrame:type:decisionHandler:"), Fn: func(_ objc.ID, _ objc.SEL, _, _, _ objc.ID, _ int, completion objc.ID) {
			dexInvokeBlock(completion, 2) // WKPermissionDecisionDeny
		}},
		{Cmd: dexSel("webView:requestDeviceOrientationAndMotionPermissionForOrigin:initiatedByFrame:decisionHandler:"), Fn: func(_ objc.ID, _ objc.SEL, _, _, _, completion objc.ID) {
			dexInvokeBlock(completion, 2) // WKPermissionDecisionDeny
		}},
	})
})

func newDexPreview(container objc.ID) *dexPreview {
	class, err := dexPreviewDelegate()
	if err != nil {
		return nil
	}
	store, err := dexWebsiteStore(uuid.Nil())
	if err != nil {
		return nil
	}
	config := dexClass("WKWebViewConfiguration").Send(dexSel("new"))
	defer config.Send(dexSel("release"))
	config.Send(dexSel("setWebsiteDataStore:"), store)
	config.Send(dexSel("preferences")).Send(dexSel("setJavaScriptCanOpenWindowsAutomatically:"), false)
	view := dexClass("WKWebView").Send(dexSel("alloc")).Send(dexSel("initWithFrame:configuration:"), dexRect{}, config)
	if view == 0 {
		return nil
	}
	delegate := objc.ID(class).Send(dexSel("new"))
	view.Send(dexSel("setNavigationDelegate:"), delegate)
	view.Send(dexSel("setUIDelegate:"), delegate)
	view.Send(dexSel("setAllowsLinkPreview:"), false)
	clipClass := "UIView"
	if runtime.GOOS == "darwin" {
		clipClass = "NSView"
	}
	clip := dexClass(clipClass).Send(dexSel("new"))
	clip.Send(dexSel("setClipsToBounds:"), true)
	clip.Send(dexSel("setHidden:"), true)
	clip.Send(dexSel("addSubview:"), view)
	container.Send(dexSel("addSubview:"), clip)
	return &dexPreview{clip: clip, view: view, delegate: delegate}
}

func (p *dexPreview) close() {
	if p == nil {
		return
	}
	p.clip.Send(dexSel("removeFromSuperview"))
	p.view.Send(dexSel("stopLoading"))
	p.view.Send(dexSel("setNavigationDelegate:"), objc.ID(0))
	p.view.Send(dexSel("setUIDelegate:"), objc.ID(0))
	p.view.Send(dexSel("removeFromSuperview"))
	p.view.Send(dexSel("release"))
	p.clip.Send(dexSel("release"))
	p.delegate.Send(dexSel("release"))
}

func (p *dexPreview) place(container objc.ID, update PreviewUpdate) {
	bounds := objc.Send[dexRect](container, dexSel("bounds"))
	flipped := runtime.GOOS == "ios" || objc.Send[bool](container, dexSel("isFlipped"))
	visible, page, ok := previewLayout(update.Frame, update.Clip, bounds.Width, bounds.Height, flipped)
	if ok {
		if runtime.GOOS == "darwin" && flipped != objc.Send[bool](p.clip, dexSel("isFlipped")) {
			page.Y = visible.Height - page.Y - page.Height
		}
		p.clip.Send(dexSel("setFrame:"), dexRect{bounds.X + visible.X, bounds.Y + visible.Y, visible.Width, visible.Height})
		p.view.Send(dexSel("setFrame:"), dexRect(page))
	}
	p.clip.Send(dexSel("setHidden:"), !ok)
}

func (p *dexPreview) load(body []byte) {
	// The only part derived from the Artifact is a base64 data URL. The shell has no JS or bridge.
	shell := `<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="light dark"><style>html,body,iframe{margin:0;width:100%;height:100%;border:0}iframe{display:block}</style><iframe title="HTML preview" sandbox="allow-scripts" referrerpolicy="no-referrer" src="data:text/html;charset=utf-8;base64,` + base64.StdEncoding.EncodeToString(body) + `"></iframe>`
	p.view.Send(dexSel("loadHTMLString:baseURL:"), dexNSString(shell), objc.ID(0))
}

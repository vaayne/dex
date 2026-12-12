//go:build darwin && !tvos && !watchos

package webview

import (
	"errors"
	"net/http"
	"runtime"
	"strings"
	"sync"

	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
)

const appleArtifactViewerURL = "about:blank"

type dexAppleArtifactPreview struct {
	view, delegate objc.ID
	allowed        bool
}

// Only the Apple main thread accesses the delegates and their views.
var dexArtifactViewers = map[objc.ID]*dexAppleArtifactPreview{}

var dexArtifactViewerDelegate = sync.OnceValues(func() (objc.Class, error) {
	return objc.RegisterClass("DexArtifactViewerDelegate", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: dexSel("webView:decidePolicyForNavigationAction:decisionHandler:"), Fn: func(self objc.ID, _ objc.SEL, view, action, decision objc.ID) {
			p := dexArtifactViewers[self]
			target := action.Send(dexSel("targetFrame"))
			req := action.Send(dexSel("request"))
			allow := p != nil && p.view == view && !p.allowed && target != 0 && objc.Send[bool](target, dexSel("isMainFrame")) &&
				!objc.Send[bool](action, dexSel("shouldPerformDownload")) && dexRequestURL(req) == appleArtifactViewerURL && dexRequestMethod(req) == http.MethodGet
			if allow {
				p.allowed = true
			}
			dexDecide(decision, allow)
		}},
		{Cmd: dexSel("webView:decidePolicyForNavigationResponse:decisionHandler:"), Fn: func(self objc.ID, _ objc.SEL, view, res, decision objc.ID) {
			p := dexArtifactViewers[self]
			response := res.Send(dexSel("response"))
			allow := p != nil && p.view == view && p.allowed && objc.Send[bool](res, dexSel("isForMainFrame")) &&
				objc.Send[bool](res, dexSel("canShowMIMEType")) && dexGoString(response.Send(dexSel("MIMEType"))) == "text/html" &&
				dexGoString(response.Send(dexSel("URL")).Send(dexSel("absoluteString"))) == appleArtifactViewerURL
			dexDecide(decision, allow)
		}},
		{Cmd: dexSel("webView:createWebViewWithConfiguration:forNavigationAction:windowFeatures:"), Fn: func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID, objc.ID) objc.ID { return 0 }},
		{Cmd: dexSel("webView:runOpenPanelWithParameters:initiatedByFrame:completionHandler:"), Fn: func(_ objc.ID, _ objc.SEL, _, _, _, completion objc.ID) { dexCompleteOpenPanel(completion, 0) }},
	})
})

func dexAppleSystemVersion() string {
	if runtime.GOOS != "ios" {
		return ""
	}
	return dexGoString(dexClass("UIDevice").Send(dexSel("currentDevice")).Send(dexSel("systemVersion")))
}

func makeDexAppleArtifactPreview(body []byte) (*dexAppleArtifactPreview, error) {
	if err := dexLoadWebKit(); err != nil {
		return nil, err
	}
	if !SupportsArtifactViewer(runtime.GOOS, dexAppleSystemVersion()) || len(body) > artifactPreviewLimit {
		return nil, errors.New("this device cannot display the Artifact preview")
	}
	class, err := dexArtifactViewerDelegate()
	if err != nil {
		return nil, err
	}
	config := dexClass("WKWebViewConfiguration").Send(dexSel("new"))
	defer config.Send(dexSel("release"))
	store, err := dexWebsiteStore([16]byte{})
	if err != nil {
		return nil, err
	}
	config.Send(dexSel("setWebsiteDataStore:"), store)
	config.Send(dexSel("preferences")).Send(dexSel("setJavaScriptCanOpenWindowsAutomatically:"), false)
	delegate := objc.ID(class).Send(dexSel("new"))
	view := dexClass("WKWebView").Send(dexSel("alloc")).Send(dexSel("initWithFrame:configuration:"), dexRect{}, config)
	if view == 0 {
		delegate.Send(dexSel("release"))
		return nil, errors.New("WebKit could not create the Artifact preview")
	}
	p := &dexAppleArtifactPreview{view: view, delegate: delegate}
	dexArtifactViewers[delegate] = p
	view.Send(dexSel("setNavigationDelegate:"), delegate)
	view.Send(dexSel("setUIDelegate:"), delegate)
	view.Send(dexSel("setAllowsLinkPreview:"), false)
	// WKWebView gets no base or workspace origin. A top-level about:blank DOM
	// with no opener has an opaque origin and no workspace cookie jar.
	html := strings.TrimPrefix(strings.ToValidUTF8(string(body), "\uFFFD"), "\uFEFF")
	html = strings.ReplaceAll(html, "\x00", "\uFFFD") // NSString needs a NUL-terminated input.
	view.Send(dexSel("loadHTMLString:baseURL:"), dexNSString(html), objc.ID(0))
	return p, nil
}

func (p *dexAppleArtifactPreview) close() {
	delete(dexArtifactViewers, p.delegate)
	p.view.Send(dexSel("setNavigationDelegate:"), objc.ID(0))
	p.view.Send(dexSel("setUIDelegate:"), objc.ID(0))
	p.view.Send(dexSel("stopLoading"))
	p.view.Send(dexSel("removeFromSuperview"))
	p.view.Send(dexSel("release"))
	p.delegate.Send(dexSel("release"))
}

type dexAppleArtifactHost struct {
	container objc.ID
	page      *dexAppleArtifactPreview
	emit      func(string, any)
}

func appleArtifactViewerOption() nsgo.Option {
	return nsgo.Component(dexArtifactPreviewComponent, func(cx *core.NativeContext) core.NativeComponent {
		class := "UIView"
		if runtime.GOOS == "darwin" {
			class = "NSView"
		}
		return &dexAppleArtifactHost{container: dexClass(class).Send(dexSel("new")), emit: cx.Emit}
	})
}

func (h *dexAppleArtifactHost) View() any { return h.container }
func (h *dexAppleArtifactHost) SetProp(name string, value any) {
	if name != "html" {
		return
	}
	if h.page != nil {
		h.page.close()
		h.page = nil
	}
	body, ok := value.([]byte)
	if !ok {
		return
	}
	p, err := makeDexAppleArtifactPreview(body)
	if err != nil {
		h.emit("failure", nil)
		return
	}
	h.page = p
	p.view.Send(dexSel("setAutoresizingMask:"), uint(2|16))
	p.view.Send(dexSel("setFrame:"), objc.Send[dexRect](h.container, dexSel("bounds")))
	h.container.Send(dexSel("addSubview:"), p.view)
}
func (*dexAppleArtifactHost) Command(string, any) {}
func (h *dexAppleArtifactHost) Close() {
	if h.page != nil {
		h.page.close()
		h.page = nil
	}
	h.container.Send(dexSel("release"))
}

//go:build darwin && !tvos && !watchos

package webview

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/vaayne/dex/apps/web"
)

const shellScheme = "dex-shell"
const shellOrigin = "dex-shell://app"

var (
	dexShellViews     = map[objc.ID]*dexAppleShellView{}
	dexShellClassOnce sync.Once
	dexShellClass     objc.Class
)

func appleShellViewerOption() nsgo.Option {
	return nsgo.Component(dexShellComponent, func(cx *core.NativeContext) core.NativeComponent {
		class := dexClass("UIView")
		if runtime.GOOS == "darwin" {
			class = dexClass("NSView")
		}
		return &dexShellHost{container: class.Send(dexSel("new")), emit: cx.Emit}
	})
}

type dexShellHost struct {
	container objc.ID
	emit      func(string, any)
	state     string
	dark      bool
	mounted   *dexAppleShellView
}

func (h *dexShellHost) View() any { return h.container }

func (h *dexShellHost) SetProp(name string, value any) {
	switch name {
	case "state":
		if s, ok := value.(string); ok {
			h.state = s
			if h.mounted != nil {
				h.mounted.pushState(s)
			}
		}
	case "dark":
		if d, ok := value.(bool); ok {
			h.dark = d
		}
	}
	h.ensureMounted()
}

func (h *dexShellHost) Command(name string, value any) {
	if h.mounted != nil && name == "pushState" {
		if s, ok := value.(string); ok {
			h.mounted.pushState(s)
		}
	}
}

func (h *dexShellHost) ensureMounted() {
	if h.mounted != nil {
		return
	}
	view, err := newDexAppleShellView(h.container, h.state, h.emit)
	if err != nil {
		return
	}
	h.mounted = view
}

func (h *dexShellHost) Close() {
	if h.mounted != nil {
		h.mounted.close()
		h.mounted = nil
	}
	if h.container != 0 {
		h.container.Send(dexSel("release"))
		h.container = 0
	}
}

type dexAppleShellView struct {
	view       objc.ID
	controller objc.ID
	delegate   objc.ID
	emit       func(string, any)
	state      string
	ready      bool
	handler    http.Handler
}

func isShellOriginURL(raw string) bool {
	return raw == shellOrigin || strings.HasPrefix(raw, shellOrigin+"/")
}

func dexAppleShellDelegateClass() (objc.Class, error) {
	var initErr error
	dexShellClassOnce.Do(func() {
		if err := dexLoadWebKit(); err != nil {
			initErr = err
			return
		}
		cls, err := objc.RegisterClass(
			"DexShellWebDelegate",
			objc.GetClass("NSObject"),
			[]*objc.Protocol{
				objc.GetProtocol("WKNavigationDelegate"),
				objc.GetProtocol("WKUIDelegate"),
				objc.GetProtocol("WKScriptMessageHandler"),
				objc.GetProtocol("WKURLSchemeHandler"),
			},
			nil,
			[]objc.MethodDef{
				{
					Cmd: dexSel("webView:startURLSchemeTask:"),
					Fn:  dexStartShellSchemeTask,
				},
				{
					Cmd: dexSel("webView:stopURLSchemeTask:"),
					Fn:  func(objc.ID, objc.SEL, objc.ID, objc.ID) {},
				},
				{
					Cmd: dexSel("userContentController:didReceiveScriptMessage:"),
					Fn:  dexShellScriptMessage,
				},
				{
					Cmd: dexSel("webView:didFinishNavigation:"),
					Fn: func(self objc.ID, _ objc.SEL, _, _ objc.ID) {
						if w := dexShellViews[self]; w != nil {
							w.ready = true
							w.pushState(w.state)
							w.view.Send(dexSel("evaluateJavaScript:completionHandler:"), dexNSString("window.dispatchEvent(new Event('dex-shell-ready'));"), objc.ID(0))
						}
					},
				},
				{
					Cmd: dexSel("webView:decidePolicyForNavigationAction:decisionHandler:"),
					Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, action objc.ID, handler objc.ID) {
						urlObj := action.Send(dexSel("request")).Send(dexSel("URL"))
						raw := dexGoString(urlObj.Send(dexSel("absoluteString")))
						dexDecide(handler, isShellOriginURL(raw))
					},
				},
				{
					Cmd: dexSel("webView:createWebViewWithConfiguration:forNavigationAction:windowFeatures:"),
					Fn:  func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID, objc.ID) objc.ID { return 0 },
				},
			},
		)
		if err != nil {
			initErr = err
			return
		}
		dexShellClass = cls
	})
	return dexShellClass, initErr
}

func newDexAppleShellView(container objc.ID, state string, emit func(string, any)) (*dexAppleShellView, error) {
	cls, err := dexAppleShellDelegateClass()
	if err != nil {
		return nil, err
	}
	delegate := objc.ID(cls).Send(dexSel("new"))
	controller := dexClass("WKUserContentController").Send(dexSel("new"))
	controller.Send(dexSel("addScriptMessageHandler:name:"), delegate, dexNSString("dexShell"))
	cfg := dexClass("WKWebViewConfiguration").Send(dexSel("new"))
	cfg.Send(dexSel("setUserContentController:"), controller)
	store := dexClass("WKWebsiteDataStore").Send(dexSel("nonPersistentDataStore"))
	cfg.Send(dexSel("setWebsiteDataStore:"), store)
	cfg.Send(dexSel("setURLSchemeHandler:forURLScheme:"), delegate, dexNSString(shellScheme))
	platform := "iOS"
	if runtime.GOOS == "darwin" {
		platform = "macOS"
	}
	cfg.Send(dexSel("setApplicationNameForUserAgent:"), dexNSString("DexShellSurface/1 DexPlatform/"+platform))
	wv := dexClass("WKWebView").Send(dexSel("alloc")).Send(dexSel("initWithFrame:configuration:"), dexRect{}, cfg)
	cfg.Send(dexSel("release"))
	wv.Send(dexSel("setNavigationDelegate:"), delegate)
	wv.Send(dexSel("setUIDelegate:"), delegate)
	dexMountAppleWebView(container, wv)

	sv := &dexAppleShellView{
		view:       wv,
		controller: controller,
		delegate:   delegate,
		emit:       emit,
		state:      state,
		handler:    web.ShellHandler(),
	}
	dexShellViews[delegate] = sv
	u := dexClass("NSURL").Send(dexSel("URLWithString:"), dexNSString(shellOrigin+"/shell.html"))
	req := dexClass("NSMutableURLRequest").Send(dexSel("requestWithURL:"), u)
	wv.Send(dexSel("loadRequest:"), req)
	return sv, nil
}

func (w *dexAppleShellView) pushState(state string) {
	w.state = state
	if !w.ready || state == "" {
		return
	}
	quoted, err := json.Marshal(state)
	if err != nil {
		return
	}
	script := `(() => { try { const next = JSON.parse(` + string(quoted) + `); window.__dexShellState = next; window.dispatchEvent(new CustomEvent('dex-shell-state', {detail: next})); } catch {} })()`
	w.view.Send(dexSel("evaluateJavaScript:completionHandler:"), dexNSString(script), objc.ID(0))
}

func (w *dexAppleShellView) close() {
	delete(dexShellViews, w.delegate)
	w.controller.Send(dexSel("removeScriptMessageHandlerForName:"), dexNSString("dexShell"))
	dexUnmountAppleWebView(w.view, w.delegate)
	w.controller.Send(dexSel("release"))
}

func dexShellScriptMessage(self objc.ID, _ objc.SEL, _ objc.ID, message objc.ID) {
	w := dexShellViews[self]
	if w == nil {
		return
	}
	frame := message.Send(dexSel("frameInfo"))
	if !objc.Send[bool](frame, dexSel("isMainFrame")) {
		return
	}
	rawURL := dexGoString(frame.Send(dexSel("request")).Send(dexSel("URL")).Send(dexSel("absoluteString")))
	if !isShellOriginURL(rawURL) {
		return
	}
	body := message.Send(dexSel("body"))
	if !objc.Send[bool](body, dexSel("isKindOfClass:"), dexClass("NSString")) {
		return
	}
	raw := dexGoString(body)
	var probe struct {
		Op string `json:"op"`
	}
	if json.Unmarshal([]byte(raw), &probe) == nil && probe.Op == "ready" {
		w.ready = true
		w.pushState(w.state)
		return
	}
	w.emit("shellMessage", raw)
}

func dexStartShellSchemeTask(self objc.ID, _ objc.SEL, view, task objc.ID) {
	w := dexShellViews[self]
	if w == nil || w.view != view {
		dexFailSchemeTask(task)
		return
	}
	req := task.Send(dexSel("request"))
	rawURL := dexGoString(req.Send(dexSel("URL")).Send(dexSel("absoluteString")))
	method := dexGoString(req.Send(dexSel("HTTPMethod")))
	if method == "" {
		method = http.MethodGet
	}
	if !isShellOriginURL(rawURL) {
		dexFailSchemeTask(task)
		return
	}
	path := strings.TrimPrefix(rawURL, shellOrigin)
	if path == "" {
		path = "/shell.html"
	}
	rec := httptest.NewRecorder()
	httpReq, err := http.NewRequest(method, path, nil)
	if err != nil {
		dexFailSchemeTask(task)
		return
	}
	w.handler.ServeHTTP(rec, httpReq)
	res := rec.Result()
	defer func() { _ = res.Body.Close() }()
	fields := dexClass("NSMutableDictionary").Send(dexSel("dictionary"))
	for key, values := range res.Header {
		fields.Send(dexSel("setObject:forKey:"), dexNSString(strings.Join(values, ", ")), dexNSString(key))
	}
	if strings.HasPrefix(path, "/assets/") {
		fields.Send(dexSel("setObject:forKey:"), dexNSString("*"), dexNSString("Access-Control-Allow-Origin"))
	}
	address := req.Send(dexSel("URL"))
	response := dexClass("NSHTTPURLResponse").Send(dexSel("alloc")).Send(dexSel("initWithURL:statusCode:HTTPVersion:headerFields:"), address, res.StatusCode, dexNSString("HTTP/1.1"), fields)
	if response == 0 {
		dexFailSchemeTask(task)
		return
	}
	task.Send(dexSel("didReceiveResponse:"), response)
	response.Send(dexSel("release"))
	if body := rec.Body.Bytes(); len(body) != 0 {
		data := dexClass("NSData").Send(dexSel("dataWithBytes:length:"), unsafe.SliceData(body), len(body)) //nolint:gosec // NSData copies bytes before returning.
		runtime.KeepAlive(body)
		task.Send(dexSel("didReceiveData:"), data)
	}
	task.Send(dexSel("didFinish"))
}

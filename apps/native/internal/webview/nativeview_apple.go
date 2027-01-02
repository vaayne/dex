//go:build darwin && !tvos && !watchos

package webview

import (
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"
	"uuid"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/vaayne/dex/apps/native/internal/bridge"
	tokens "github.com/vaayne/dex/apps/native/internal/theme"
	"github.com/vaayne/dex/internal/artifact"
)

const (
	artifactPreviewUA  = "DexHtmlPreview/1"
	artifactViewerUA   = "DexArtifactViewer/1"
	tailRemoteRecallUA = "DexTailRemoteRecall/1"
)

// Options returns the NSGo registration for the workspace view.
func Options() []nsgo.Option {
	return []nsgo.Option{nsgo.Component(dexWebComponent, func(cx *core.NativeContext) core.NativeComponent {
		class := dexClass("UIView")
		if runtime.GOOS == "darwin" {
			class = dexClass("NSView")
			if tracked, err := dexFocusContainerClass(); err == nil {
				class = objc.ID(tracked)
			}
		}
		return &dexWorkspaceHost{container: class.Send(dexSel("new")), emit: cx.Emit}
	}), appleArtifactViewerOption(), appleShellViewerOption()}
}

var dexStoreUnmountWaiters = map[uuid.UUID][]func(){}

func dexStoreActive(id uuid.UUID) bool {
	for _, w := range dexWebViews {
		if w.storeID == id {
			return true
		}
	}
	return false
}

func dexNotifyStoreUnmounted(id uuid.UUID) {
	if dexStoreActive(id) {
		return
	}
	waiters := dexStoreUnmountWaiters[id]
	delete(dexStoreUnmountWaiters, id)
	for _, fn := range waiters {
		fn()
	}
}

// ClearProfile delegates to ClearSiteData because Apple isolates each workspace
// in its own persistent WKWebsiteDataStore.
func ClearProfile(cx *core.Scope, oldOrigin string, _ bool, done func(supported bool, err error)) {
	ClearSiteData(cx, oldOrigin, func(err error) { done(true, err) })
}

// ClearSiteData removes the previous workspace's sign-in data.
// When views still hold the store, waits deterministically for the last unmount.
func ClearSiteData(cx *core.Scope, oldOrigin string, done func(error)) {
	answer := func(err error) { cx.Post(func() { done(err) }) }
	canonical, ok := CanonicalOrigin(oldOrigin, runtime.GOOS == "darwin")
	if !ok || canonical != oldOrigin {
		answer(errors.New("cannot clear the Dex data store without its origin"))
		return
	}
	id := dexStoreID(canonical)
	if err := dexOnAppleMain(func() {
		if !dexStoreActive(id) {
			dexRemoveStore(id, answer)
			return
		}
		dexStoreUnmountWaiters[id] = append(dexStoreUnmountWaiters[id], func() {
			dexRemoveStore(id, answer)
		})
	}); err != nil {
		answer(err)
	}
}

func dexRemoveStore(id uuid.UUID, done func(error)) {
	for _, w := range dexWebViews {
		if w.storeID == id {
			done(errors.New("the previous Dex web view is still mounted"))
			return
		}
	}
	if err := dexLoadWebKit(); err != nil {
		done(err)
		return
	}
	store, err := dexWebsiteStore(id)
	if err != nil {
		done(err)
		return
	}
	// WebKit can keep a named store alive after its last view is released.
	// Clear its data through that same live store and verify the result.
	store.Send(dexSel("retain"))
	types := dexClass("WKWebsiteDataStore").Send(dexSel("allWebsiteDataTypes")).Send(dexSel("retain"))
	answer := func(err error) {
		types.Send(dexSel("release"))
		store.Send(dexSel("release"))
		done(err)
	}
	// A web view that just closed can still write data, so a record can come back after the
	// removal. Wait and remove again before the result is a failure.
	var remove func(retries int)
	retry := func(retries int, err error) {
		if retries == 0 {
			answer(err)
			return
		}
		time.AfterFunc(200*time.Millisecond, func() {
			if err := dexOnAppleMain(func() { remove(retries - 1) }); err != nil {
				answer(err)
			}
		})
	}
	remove = func(retries int) {
		finished := objc.NewBlock(func(objc.Block) {
			verified := objc.NewBlock(func(_ objc.Block, records objc.ID) {
				if records == 0 {
					answer(errors.New("WebKit did not return the Dex website data"))
					return
				}
				if objc.Send[uint](records, dexSel("count")) != 0 {
					retry(retries, fmt.Errorf("WebKit did not clear the Dex website data: %s", dexGoString(records.Send(dexSel("description")))))
					return
				}
				cookies := store.Send(dexSel("httpCookieStore"))
				if cookies == 0 {
					answer(errors.New("WebKit did not return the Dex cookie store"))
					return
				}
				checked := objc.NewBlock(func(_ objc.Block, list objc.ID) {
					if list == 0 {
						answer(errors.New("WebKit did not return the Dex cookies"))
						return
					}
					if objc.Send[uint](list, dexSel("count")) != 0 {
						retry(retries, errors.New("WebKit did not clear the Dex cookies"))
						return
					}
					answer(nil)
				})
				defer checked.Release()
				cookies.Send(dexSel("getAllCookies:"), checked)
			})
			defer verified.Release()
			store.Send(dexSel("fetchDataRecordsOfTypes:completionHandler:"), types, verified)
		})
		defer finished.Release()
		past := dexClass("NSDate").Send(dexSel("distantPast"))
		store.Send(dexSel("removeDataOfTypes:modifiedSince:completionHandler:"), types, past, finished)
	}
	remove(5)
}

var dexSel = objc.RegisterName

func dexClass(name string) objc.ID { return objc.ID(objc.GetClass(name)) }

func dexNSString(text string) objc.ID {
	return dexClass("NSString").Send(dexSel("stringWithUTF8String:"), text)
}

func dexRequestURL(req objc.ID) string {
	return dexGoString(req.Send(dexSel("URL")).Send(dexSel("absoluteString")))
}

func dexRequestMethod(req objc.ID) string { return dexGoString(req.Send(dexSel("HTTPMethod"))) }

func dexGoString(id objc.ID) string {
	if id == 0 {
		return ""
	}
	return objc.Send[string](id, dexSel("UTF8String"))
}

func dexStoreID(origin string) uuid.UUID {
	// A stable version 8 UUID keeps login on retry without sharing cookies
	// between different schemes, hosts or ports, even if the app stops during a switch.
	hash := sha256.Sum256([]byte("dex/apple/workspace/" + origin))
	id := uuid.UUID(hash[:16])
	id[6] = id[6]&0x0f | 0x80
	id[8] = id[8]&0x3f | 0x80
	return id
}

func dexStoreIdentifier(id uuid.UUID) objc.ID {
	return dexClass("NSUUID").Send(dexSel("alloc")).Send(dexSel("initWithUUIDString:"), dexNSString(id.String())).Send(dexSel("autorelease"))
}

var dexLoadWebKit = sync.OnceValue(func() error {
	_, err := purego.Dlopen("/System/Library/Frameworks/WebKit.framework/WebKit", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	return err
})

type dexMainQueue struct {
	id    uintptr
	async func(uintptr, objc.Block)
}

var dexGetMainQueue = sync.OnceValues(func() (dexMainQueue, error) {
	lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return dexMainQueue{}, err
	}
	queue, err := purego.Dlsym(lib, "_dispatch_main_q")
	if err != nil {
		return dexMainQueue{}, err
	}
	var async func(uintptr, objc.Block)
	purego.RegisterLibFunc(&async, lib, "dispatch_async")
	return dexMainQueue{queue, async}, nil
})

func dexOnAppleMain(fn func()) error {
	q, err := dexGetMainQueue()
	if err != nil {
		return err
	}
	work := objc.NewBlock(func(objc.Block) { fn() })
	defer work.Release()
	q.async(q.id, work)
	return nil
}

type dexOrigin struct {
	scheme string
	host   string
	port   uint16
}

func dexParseOrigin(raw string) (dexOrigin, *url.URL) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return dexOrigin{}, nil
	}
	var port uint64
	switch u.Scheme {
	case "https":
		port = 443
	case "http":
		port = 80
	case "dex-local":
		if u.Host != "workspace" {
			return dexOrigin{}, nil
		}
		return dexOrigin{scheme: u.Scheme, host: u.Host}, u
	default:
		return dexOrigin{}, nil
	}
	if p := u.Port(); p != "" {
		port, err = strconv.ParseUint(p, 10, 16)
		if err != nil || port == 0 {
			return dexOrigin{}, nil
		}
	}
	return dexOrigin{u.Scheme, strings.ToLower(u.Hostname()), uint16(port)}, u
}

type dexWorkspaceHost struct {
	container  objc.ID
	page       *dexAppleWebView
	emit       func(string, any)
	configured bool
	dark       bool
	closed     bool
}

func (h *dexWorkspaceHost) View() any { return h.container }

func (h *dexWorkspaceHost) SetProp(name string, value any) {
	if h.closed {
		return
	}
	if name == "dark" {
		h.dark, _ = value.(bool)
		if h.page != nil {
			applyDexAppleBackground(h.container, h.page.view, h.page.local != nil, h.dark)
		}
		return
	}
	if name != "config" || h.configured {
		return
	}
	h.configured = true
	encoded, _ := value.(string)
	var config Config
	if json.Unmarshal([]byte(encoded), &config) != nil || !config.valid() {
		h.emit("failure", nil)
		return
	}
	raw := config.Origin
	address, storeID := bridge.AppleOrigin, dexStoreID(LocalTarget)
	if raw != LocalTarget {
		canonical, ok := CanonicalOrigin(raw, runtime.GOOS == "darwin")
		if !ok || canonical != raw {
			h.emit("failure", nil)
			return
		}
		address, storeID = canonical, dexStoreID(canonical)
	}
	origin, _ := dexParseOrigin(address)
	openDexAppleWebView(origin, storeID, !config.DisableViewer, h.emit, func(page *dexAppleWebView, err error) {
		if h.closed {
			if page != nil {
				page.close()
			}
			return
		}
		h.mount(page, err, address, config)
	})
}

func (h *dexWorkspaceHost) mount(page *dexAppleWebView, err error, address string, config Config) {
	if err != nil {
		h.emit("failure", nil)
		return
	}
	h.page = page
	// A failed local isolation rule must also suppress the capability in geometry.
	h.emit("htmlPreview", page.previews != nil)
	applyDexAppleBackground(h.container, page.view, page.local != nil, h.dark)
	dexMountAppleWebView(h.container, page.view)
	if runtime.GOOS == "darwin" {
		if class, err := dexFocusContainerClass(); err == nil && h.container.Class() == class {
			dexFocusContainers[h.container] = page
			page.observeWindow(h.container.Send(dexSel("window")))
		}
	}
	page.loadWorkspace(address, config)
}

// Shared native sizing only: each web surface retains its own configuration and delegates.
func dexMountAppleWebView(container, view objc.ID) {
	const flexibleWidthAndHeight = 2 | 16 // AppKit and UIKit
	view.Send(dexSel("setAutoresizingMask:"), uint(flexibleWidthAndHeight))
	view.Send(dexSel("setFrame:"), objc.Send[dexRect](container, dexSel("bounds")))
	container.Send(dexSel("addSubview:"), view)
}

func (w *dexAppleWebView) loadWorkspace(address string, config Config) {
	target := address + config.InitialPath
	if config.AuthToken == "" {
		w.load(target, http.MethodGet)
		return
	}
	// Parse a response cookie against the origin URL. No Domain attribute
	// means the cookie is host-only. WebKit recognizes the HTTP-only flag.
	//nolint:gosec // G124: HTTPS cookies are Secure. Plain HTTP is limited to macOS 127.0.0.1.
	value := (&http.Cookie{Name: "dex_session", Value: config.AuthToken, Path: "/", HttpOnly: true,
		Secure: w.origin.scheme == "https", SameSite: http.SameSiteStrictMode}).String()
	fields := dexClass("NSDictionary").Send(dexSel("dictionaryWithObject:forKey:"), dexNSString(value), dexNSString("Set-Cookie"))
	originURL := dexClass("NSURL").Send(dexSel("URLWithString:"), dexNSString(address))
	cookies := dexClass("NSHTTPCookie").Send(dexSel("cookiesWithResponseHeaderFields:forURL:"), fields, originURL)
	cookie := cookies.Send(dexSel("firstObject"))
	if cookie == 0 {
		w.emit("failure", nil)
		return
	}
	store := w.view.Send(dexSel("configuration")).Send(dexSel("websiteDataStore")).Send(dexSel("httpCookieStore"))
	finished := objc.NewBlock(func(objc.Block) {
		if dexWebViews[w.delegate] == w {
			w.load(target, http.MethodGet)
		}
	})
	defer finished.Release()
	store.Send(dexSel("setCookie:completionHandler:"), cookie, finished)
}

func (h *dexWorkspaceHost) Command(name string, value any) {
	if h.page == nil {
		return
	}
	if raw, ok := value.(string); ok {
		h.page.command(name, raw)
	}
}

func (h *dexWorkspaceHost) Close() {
	h.closed = true
	delete(dexFocusContainers, h.container)
	if h.page != nil {
		h.page.close()
	}
	h.container.Send(dexSel("release"))
}

type dexAppleWebView struct {
	viewer       objc.ID
	viewerRecall objc.ID
	viewerStore  objc.ID
	view         objc.ID
	delegate     objc.ID
	controller   objc.ID
	origin       dexOrigin
	storeID      uuid.UUID
	allowViewer  bool
	emit         func(string, any)
	local        *dexAppleLocal
	previews     artifactPreviewPermits

	openPanel    objc.ID
	pickingFiles bool

	focusWindow objc.ID
}

type dexAppleLocal struct {
	sequence uint64
	tasks    map[string]objc.ID
}

// Only the Apple main thread accesses the delegates and their views.
var dexWebViews = map[objc.ID]*dexAppleWebView{}

var dexWebDelegate = sync.OnceValues(func() (objc.Class, error) {
	methods := []objc.MethodDef{
		{Cmd: dexSel("webView:startURLSchemeTask:"), Fn: dexStartSchemeTask},
		{Cmd: dexSel("webView:stopURLSchemeTask:"), Fn: dexStopSchemeTask},
		{Cmd: dexSel("userContentController:didReceiveScriptMessage:"), Fn: dexReceiveScriptMessage},
		{Cmd: dexSel("dexTailRemoteRecall:"), Fn: dexTailRemoteRecall},
		{Cmd: dexSel("webView:decidePolicyForNavigationAction:decisionHandler:"), Fn: dexNavigationAction},
		{Cmd: dexSel("webView:decidePolicyForNavigationResponse:decisionHandler:"), Fn: dexNavigationResponse},
		{Cmd: dexSel("webView:createWebViewWithConfiguration:forNavigationAction:windowFeatures:"),
			Fn: func(_ objc.ID, _ objc.SEL, _, _, _, _ objc.ID) objc.ID { return 0 }},
		{Cmd: dexSel("webView:didStartProvisionalNavigation:"), Fn: func(self objc.ID, _ objc.SEL, _, _ objc.ID) {
			if w := dexWebViews[self]; w != nil {
				clear(w.previews)
				w.finishOpenPanel(nil)
				w.closeViewer()
				w.emit("hostReset", nil)
			}
		}},
		{Cmd: dexSel("webView:didFinishNavigation:"), Fn: func(self objc.ID, _ objc.SEL, _, _ objc.ID) {
			if w := dexWebViews[self]; w != nil {
				w.emit("finished", nil)
			}
		}},
		{Cmd: dexSel("webView:didFailNavigation:withError:"), Fn: dexNavigationFailure},
		{Cmd: dexSel("webView:didFailProvisionalNavigation:withError:"), Fn: dexNavigationFailure},
		{Cmd: dexSel("webViewWebContentProcessDidTerminate:"), Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
			if w := dexWebViews[self]; w != nil {
				clear(w.previews)
				w.closeViewer()
				w.emit("failure", nil)
			}
		}},
	}
	if runtime.GOOS == "darwin" {
		methods = append(methods,
			objc.MethodDef{Cmd: dexSel("webView:runOpenPanelWithParameters:initiatedByFrame:completionHandler:"), Fn: dexRunOpenPanel},
			objc.MethodDef{Cmd: dexSel("dexKeyWindowChanged:"), Fn: dexKeyWindowChanged},
		)
	}
	return objc.RegisterClass("DexWorkspaceNavigationDelegate", objc.GetClass("NSObject"), nil, nil, methods)
})

// Only the capable iOS workspace opts into the public frame-aware file picker.
var dexIOSPreviewDelegate = sync.OnceValues(func() (objc.Class, error) {
	parent, err := dexWebDelegate()
	if err != nil {
		return 0, err
	}
	return objc.RegisterClass("DexPreviewWorkspaceDelegate", parent, nil, nil, []objc.MethodDef{
		{Cmd: dexSel("webView:runOpenPanelWithParameters:initiatedByFrame:completionHandler:"), Fn: dexRunOpenPanel},
	})
})

// WKURLSchemeTask's mainDocumentURL is the same for both the workspace
// and its data iframe. Filter by WebKit's actual child-frame load context
// before that task can reach the Local handler, without restricting HTTP(S).
const dexLocalArtifactRule = `[{"trigger":{"url-filter":"^dex-local:","load-context":["child-frame"]},"action":{"type":"block"}}]`

func openDexAppleWebView(origin dexOrigin, id uuid.UUID, allowViewer bool, emit func(string, any), done func(*dexAppleWebView, error)) {
	if origin.scheme != "dex-local" || !supportsAppleArtifactViewer(runtime.GOOS, dexAppleSystemVersion()) {
		done(makeDexAppleWebView(origin, id, allowViewer, emit, 0))
		return
	}
	if err := dexLoadWebKit(); err != nil {
		done(nil, err)
		return
	}
	store := dexClass("WKContentRuleListStore").Send(dexSel("defaultStore"))
	if store == 0 {
		done(makeDexAppleWebView(origin, id, allowViewer, emit, 0))
		return
	}
	complete := objc.NewBlock(func(_ objc.Block, rule, err objc.ID) {
		if err != 0 {
			rule = 0
		}
		// On failure, keep the workspace but suppress the preview capability.
		done(makeDexAppleWebView(origin, id, allowViewer, emit, rule))
	})
	defer complete.Release()
	store.Send(dexSel("compileContentRuleListForIdentifier:encodedContentRuleList:completionHandler:"), dexNSString("DexLocalArtifactIsolation-v1"), dexNSString(dexLocalArtifactRule), complete)
}

func makeDexAppleWebView(origin dexOrigin, id uuid.UUID, allowViewer bool, emit func(string, any), localPreviewRule objc.ID) (*dexAppleWebView, error) {
	version := dexAppleSystemVersion()
	preview := supportsAppleArtifactViewer(runtime.GOOS, version) && (origin.scheme != "dex-local" || localPreviewRule != 0)
	if err := dexLoadWebKit(); err != nil {
		return nil, err
	}
	delegate, err := dexWebDelegate()
	if err == nil && preview && runtime.GOOS == "ios" {
		delegate, err = dexIOSPreviewDelegate()
	}
	if err != nil {
		return nil, err
	}
	store, err := dexWebsiteStore(id)
	if err != nil {
		return nil, err
	}
	config := dexClass("WKWebViewConfiguration").Send(dexSel("new"))
	defer config.Send(dexSel("release"))
	config.Send(dexSel("setWebsiteDataStore:"), store)
	agent := appleWorkspaceAgent(runtime.GOOS)
	if allowViewer && runtime.GOOS == "ios" {
		agent += " " + tailRemoteRecallUA
	}
	if preview {
		agent += " " + artifactPreviewUA
	}
	if SupportsArtifactViewer(runtime.GOOS, version) {
		agent += " " + artifactViewerUA
	}
	config.Send(dexSel("setApplicationNameForUserAgent:"), dexNSString(agent))
	config.Send(dexSel("preferences")).Send(dexSel("setJavaScriptCanOpenWindowsAutomatically:"), false)
	controller := config.Send(dexSel("userContentController"))
	w := &dexAppleWebView{delegate: objc.ID(delegate).Send(dexSel("new")), controller: controller, origin: origin, storeID: id, allowViewer: allowViewer, emit: emit}
	if preview {
		w.previews = make(artifactPreviewPermits)
	}
	controller.Send(dexSel("addScriptMessageHandler:name:"), w.delegate, dexNSString("dexHost"))
	if origin.scheme == "dex-local" {
		if preview {
			controller.Send(dexSel("addContentRuleList:"), localPreviewRule)
		}
		w.local = &dexAppleLocal{tasks: make(map[string]objc.ID)}
		config.Send(dexSel("setURLSchemeHandler:forURLScheme:"), w.delegate, dexNSString(origin.scheme))
		controller.Send(dexSel("addScriptMessageHandler:name:"), w.delegate, dexNSString("dexLocal"))
		script := dexClass("WKUserScript").Send(dexSel("alloc")).Send(dexSel("initWithSource:injectionTime:forMainFrameOnly:"), dexNSString(bridge.Script()), 0, true)
		controller.Send(dexSel("addUserScript:"), script)
		script.Send(dexSel("release"))
	}
	view := dexClass("WKWebView").Send(dexSel("alloc")).Send(dexSel("initWithFrame:configuration:"), dexRect{}, config)
	if view == 0 {
		w.delegate.Send(dexSel("release"))
		return nil, errors.New("WebKit could not create the Dex web view")
	}
	view.Send(dexSel("setAllowsLinkPreview:"), false)
	w.view = view
	dexWebViews[w.delegate] = w
	view.Send(dexSel("setNavigationDelegate:"), w.delegate)
	view.Send(dexSel("setUIDelegate:"), w.delegate)
	return w, nil
}

func applyDexAppleBackground(container, view objc.ID, local, dark bool) {
	rgb := tokens.Light().Background
	if dark {
		rgb = tokens.Dark().Background
	}
	if runtime.GOOS == "darwin" && !local {
		rgb = tokens.Light().Sidebar
		if dark {
			rgb = tokens.Dark().Sidebar
		}
	}
	r := float64((rgb>>16)&0xff) / 255.0
	g := float64((rgb>>8)&0xff) / 255.0
	b := float64(rgb&0xff) / 255.0
	var color objc.ID
	if runtime.GOOS == "darwin" {
		class := dexClass("NSColor")
		draw := dexClass("NSNumber").Send(dexSel("numberWithBool:"), !local)
		view.Send(dexSel("setValue:forKey:"), draw, dexNSString("drawsBackground"))
		if local {
			color = class.Send(dexSel("clearColor"))
		} else {
			color = class.Send(dexSel("colorWithSRGBRed:green:blue:alpha:"), r, g, b, 1.0)
			container.Send(dexSel("setWantsLayer:"), true)
			container.Send(dexSel("layer")).Send(dexSel("setBackgroundColor:"), color.Send(dexSel("CGColor")))
		}
	} else {
		color = dexClass("UIColor").Send(dexSel("colorWithRed:green:blue:alpha:"), r, g, b, 1.0)
		container.Send(dexSel("setBackgroundColor:"), color)
		view.Send(dexSel("setBackgroundColor:"), color)
	}
	underPage := dexSel("setUnderPageBackgroundColor:")
	if objc.Send[bool](view, dexSel("respondsToSelector:"), underPage) {
		view.Send(underPage, color)
	}
}

func dexWebsiteStore(id uuid.UUID) (objc.ID, error) {
	storeClass := dexClass("WKWebsiteDataStore")
	var store objc.ID
	if id == uuid.Nil() {
		store = storeClass.Send(dexSel("nonPersistentDataStore"))
	} else {
		get := dexSel("dataStoreForIdentifier:")
		if !objc.Send[bool](storeClass, dexSel("respondsToSelector:"), get) {
			return 0, errors.New("this Apple system does not support a dedicated Dex data store")
		}
		store = storeClass.Send(get, dexStoreIdentifier(id))
	}
	if store == 0 {
		return 0, errors.New("WebKit could not open a Dex data store")
	}
	return store, nil
}

type dexRect struct{ X, Y, Width, Height float64 }

func (w *dexAppleWebView) load(raw, method string) {
	nativeURL := dexClass("NSURL").Send(dexSel("URLWithString:"), dexNSString(raw))
	if nativeURL == 0 {
		w.emit("failure", nil)
		return
	}
	request := dexClass("NSMutableURLRequest").Send(dexSel("requestWithURL:"), nativeURL)
	request.Send(dexSel("setHTTPMethod:"), dexNSString(method))
	w.view.Send(dexSel("loadRequest:"), request)
}

func (w *dexAppleWebView) close() {
	w.closeViewer()
	if w.viewerStore != 0 {
		w.viewerStore.Send(dexSel("release"))
		w.viewerStore = 0
	}
	clear(w.previews)
	w.stopObservingWindow()
	w.finishOpenPanel(nil)
	delete(dexWebViews, w.delegate)
	w.controller.Send(dexSel("removeScriptMessageHandlerForName:"), dexNSString("dexHost"))
	if w.local != nil {
		w.controller.Send(dexSel("removeScriptMessageHandlerForName:"), dexNSString("dexLocal"))
		clear(w.local.tasks)
	}
	dexUnmountAppleWebView(w.view, w.delegate)
	dexNotifyStoreUnmounted(w.storeID)
}

// Only share teardown; the workspace and the viewer never share WebKit state.
func dexUnmountAppleWebView(view, delegate objc.ID) {
	view.Send(dexSel("setNavigationDelegate:"), objc.ID(0))
	view.Send(dexSel("setUIDelegate:"), objc.ID(0))
	view.Send(dexSel("stopLoading"))
	view.Send(dexSel("removeFromSuperview"))
	view.Send(dexSel("release"))
	delegate.Send(dexSel("release"))
}

func dexStartSchemeTask(self objc.ID, _ objc.SEL, view, task objc.ID) {
	w := dexWebViews[self]
	if w == nil || w.view != view {
		dexFailSchemeTask(task)
		return
	}
	request := task.Send(dexSel("request"))
	raw := dexRequestURL(request)
	if w.local == nil {
		dexFailSchemeTask(task)
		return
	}
	if origin, _ := dexParseOrigin(raw); origin != w.origin {
		dexFailSchemeTask(task)
		return
	}
	w.local.sequence++
	id := strconv.FormatUint(w.local.sequence, 10)
	headers := make(http.Header)
	fields := request.Send(dexSel("allHTTPHeaderFields"))
	keys := fields.Send(dexSel("keyEnumerator"))
	for key := keys.Send(dexSel("nextObject")); key != 0; key = keys.Send(dexSel("nextObject")) {
		headers.Set(dexGoString(key), dexGoString(fields.Send(dexSel("objectForKey:"), key)))
	}
	body, err := bridge.EncodeStaticRequest(id, dexGoString(request.Send(dexSel("HTTPMethod"))), raw, headers)
	if err != nil {
		dexFailSchemeTask(task)
		return
	}
	w.local.tasks[id] = task
	w.emit("localStatic", string(body))
}

func dexStopSchemeTask(self objc.ID, _ objc.SEL, _, task objc.ID) {
	if w := dexWebViews[self]; w != nil && w.local != nil {
		for id, pending := range w.local.tasks {
			if pending == task {
				delete(w.local.tasks, id)
				return
			}
		}
	}
}

func dexFailSchemeTask(task objc.ID) {
	err := dexClass("NSError").Send(dexSel("errorWithDomain:code:userInfo:"), dexNSString("NSURLErrorDomain"), -1002, objc.ID(0))
	task.Send(dexSel("didFailWithError:"), err)
}

func dexReceiveScriptMessage(self objc.ID, _ objc.SEL, _, message objc.ID) {
	w := dexWebViews[self]
	if w == nil {
		return
	}
	frame := message.Send(dexSel("frameInfo"))
	if !objc.Send[bool](frame, dexSel("isMainFrame")) {
		return
	}
	origin, _ := dexParseOrigin(dexGoString(frame.Send(dexSel("request")).Send(dexSel("URL")).Send(dexSel("absoluteString"))))
	body := message.Send(dexSel("body"))
	if origin != w.origin || !objc.Send[bool](body, dexSel("isKindOfClass:"), dexClass("NSString")) {
		return
	}
	switch dexGoString(message.Send(dexSel("name"))) {
	case "dexLocal":
		if w.local != nil {
			w.emit("localMessage", dexGoString(body))
		}
	case "dexHost":
		raw := dexGoString(body)
		if w.allowViewer && w.viewerMessage(raw) {
			return
		}
		w.emit("hostMessage", raw)
	}
}

func (w *dexAppleWebView) command(name, raw string) {
	if name == "hostEvent" {
		origin, _ := dexParseOrigin(dexGoString(w.view.Send(dexSel("URL")).Send(dexSel("absoluteString"))))
		if origin != w.origin {
			return
		}
		data, err := json.Marshal(raw)
		if err == nil {
			script := `(() => {const {name, detail} = JSON.parse(` + string(data) + `); window.dispatchEvent(new CustomEvent(name, {detail}));})()`
			w.view.Send(dexSel("evaluateJavaScript:completionHandler:"), dexNSString(script), objc.ID(0))
		}
		return
	}
	if name == "openPanelResult" {
		w.pickingFiles = false
		var paths []string
		if err := json.Unmarshal([]byte(raw), &paths); err != nil {
			paths = nil
		}
		w.finishOpenPanel(paths)
		return
	}
	if w.local == nil {
		return
	}
	switch name {
	case "eval":
		w.view.Send(dexSel("evaluateJavaScript:completionHandler:"), dexNSString(raw), objc.ID(0))
	case "staticResult":
		var result bridge.StaticResult
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			return
		}
		task := w.local.tasks[result.ID]
		if task == 0 {
			return
		}
		delete(w.local.tasks, result.ID)
		request := task.Send(dexSel("request"))
		address := request.Send(dexSel("URL"))
		fields := dexClass("NSMutableDictionary").Send(dexSel("dictionary"))
		for key, values := range result.Response.Headers {
			fields.Send(dexSel("setObject:forKey:"), dexNSString(strings.Join(values, ", ")), dexNSString(key))
		}
		// WebKit can request module scripts with CORS from a custom-scheme page.
		if strings.HasPrefix(dexGoString(address.Send(dexSel("path"))), "/assets/") {
			fields.Send(dexSel("setObject:forKey:"), dexNSString("*"), dexNSString("Access-Control-Allow-Origin"))
		}
		response := dexClass("NSHTTPURLResponse").Send(dexSel("alloc")).Send(dexSel("initWithURL:statusCode:HTTPVersion:headerFields:"), address, result.Response.Status, dexNSString("HTTP/1.1"), fields)
		if response == 0 {
			dexFailSchemeTask(task)
			return
		}
		task.Send(dexSel("didReceiveResponse:"), response)
		response.Send(dexSel("release"))
		if body := result.Response.Body; len(body) != 0 {
			data := dexClass("NSData").Send(dexSel("dataWithBytes:length:"), unsafe.SliceData(body), len(body)) //nolint:gosec // NSData copies the bytes before this call returns.
			runtime.KeepAlive(body)
			task.Send(dexSel("didReceiveData:"), data)
		}
		task.Send(dexSel("didFinish"))
	}
}

func dexRunOpenPanel(self objc.ID, _ objc.SEL, view, params, frame, completion objc.ID) {
	w := dexWebViews[self]
	if w == nil || w.view != view || w.pickingFiles || !objc.Send[bool](frame, dexSel("isMainFrame")) {
		dexCompleteOpenPanel(completion, 0)
		return
	}
	address := frame.Send(dexSel("request")).Send(dexSel("URL"))
	origin, _ := dexParseOrigin(dexGoString(address.Send(dexSel("absoluteString"))))
	if origin == (dexOrigin{}) || origin != w.origin {
		dexCompleteOpenPanel(completion, 0)
		return
	}
	w.openPanel = completion.Send(dexSel("copy"))
	// A navigation cancels WebKit's request. Keep the sheet's slot until its result
	// returns so a late selection cannot reach the next page.
	w.pickingFiles = true
	w.emit("openPanel", objc.Send[bool](params, dexSel("allowsMultipleSelection")))
}

func (w *dexAppleWebView) finishOpenPanel(paths []string) {
	block := w.openPanel
	if block == 0 {
		return
	}
	w.openPanel = 0
	var urls objc.ID
	if len(paths) > 0 {
		urls = dexClass("NSMutableArray").Send(dexSel("arrayWithCapacity:"), len(paths))
		for _, path := range paths {
			file := dexClass("NSURL").Send(dexSel("fileURLWithPath:"), dexNSString(path))
			urls.Send(dexSel("addObject:"), file)
		}
	}
	dexCompleteOpenPanel(block, urls)
	block.Send(dexSel("release"))
}

func dexCompleteOpenPanel(block, urls objc.ID) { dexInvokeBlock(block, uintptr(urls)) }

func dexNavigationAction(self objc.ID, _ objc.SEL, view, action, decision objc.ID) {
	w := dexWebViews[self]
	if w == nil || w.origin == (dexOrigin{}) {
		dexDecide(decision, false)
		return
	}
	target := action.Send(dexSel("targetFrame"))
	main := target == 0 || objc.Send[bool](target, dexSel("isMainFrame"))
	request := action.Send(dexSel("request"))
	raw := dexRequestURL(request)
	if main {
		source := action.Send(dexSel("sourceFrame"))
		if !objc.Send[bool](source, dexSel("isMainFrame")) && dexRequestURL(source.Send(dexSel("request"))) != "" {
			dexDecide(decision, false)
			return
		}
	} else {
		source := action.Send(dexSel("sourceFrame"))
		from, _ := dexParseOrigin(dexRequestURL(source.Send(dexSel("request"))))
		trusted := objc.Send[bool](source, dexSel("isMainFrame")) && from == w.origin
		normal := objc.Send[int](action, dexSel("navigationType")) == -1 && // WKNavigationTypeOther
			!objc.Send[bool](action, dexSel("shouldPerformDownload"))
		allow := view == w.view && w.previews.allowAction(raw, dexRequestMethod(request), trusted, target != 0, normal)
		dexDecide(decision, allow)
		return
	}
	origin, u := dexParseOrigin(raw)
	if main && origin == w.origin && u != nil && artifact.IsRawVersionPath(u.EscapedPath()) {
		// Artifact bytes may be fetched or saved, but not loaded as a top-level
		// workspace document, even on Apple systems without preview support.
		dexDecide(decision, false)
		return
	}
	if origin == w.origin && target != 0 && (w.local == nil || main) {
		dexDecide(decision, true)
		return
	}
	settings := target != 0 && main && raw == SettingsURL
	external := main && origin != w.origin && u != nil && origin.scheme == "https" && (w.local != nil || !strings.ContainsAny(raw, "?#"))
	activated := (settings || external) &&
		dexGoString(request.Send(dexSel("HTTPMethod"))) == "GET" &&
		objc.Send[int](action, dexSel("navigationType")) == 0 && // WKNavigationTypeLinkActivated
		!objc.Send[bool](view, dexSel("isLoading")) &&
		!objc.Send[bool](action, dexSel("shouldPerformDownload"))
	if activated {
		source := action.Send(dexSel("sourceFrame"))
		from, _ := dexParseOrigin(dexGoString(source.Send(dexSel("request")).Send(dexSel("URL")).Send(dexSel("absoluteString"))))
		activated = objc.Send[bool](source, dexSel("isMainFrame")) && from == w.origin
	}
	// Never let WebKit create a popup. Do not replay the original request.
	dexDecide(decision, false)
	switch {
	case activated && settings:
		w.emit("settings", nil)
	case activated && external:
		w.emit("external", raw)
	case main && origin != w.origin:
		w.emit("blocked", nil)
	}
}

func dexNavigationResponse(self objc.ID, _ objc.SEL, view, response, decision objc.ID) {
	w := dexWebViews[self]
	res := response.Send(dexSel("response"))
	raw := dexGoString(res.Send(dexSel("URL")).Send(dexSel("absoluteString")))
	if w != nil && !objc.Send[bool](response, dexSel("isForMainFrame")) {
		allow := view == w.view && w.previews.allowResponse(raw, dexGoString(res.Send(dexSel("MIMEType"))), false, objc.Send[bool](response, dexSel("canShowMIMEType")))
		dexDecide(decision, allow)
		return
	}
	origin, u := dexParseOrigin(raw)
	allow := w != nil && origin != (dexOrigin{}) && origin == w.origin
	main := objc.Send[bool](response, dexSel("isForMainFrame"))
	// Also reject a raw document reached through redirect or any response path
	// that didn't run the corresponding action check. No preview flag gates it.
	if allow && main && u != nil && artifact.IsRawVersionPath(u.EscapedPath()) {
		dexDecide(decision, false)
		return
	}
	if allow && w.local == nil && main &&
		objc.Send[bool](res, dexSel("isKindOfClass:"), dexClass("NSHTTPURLResponse")) {
		status := objc.Send[int](res, dexSel("statusCode"))
		if status == http.StatusUnauthorized {
			dexDecide(decision, false)
			w.emit("authRequired", nil)
			return
		}
		if status >= 500 && status < 600 {
			dexDecide(decision, false)
			w.emit("failure", nil)
			return
		}
	}
	dexDecide(decision, allow)
}

func dexNavigationFailure(self objc.ID, _ objc.SEL, _, _, err objc.ID) {
	w := dexWebViews[self]
	if w == nil {
		return
	}
	domain := dexGoString(err.Send(dexSel("domain")))
	code := objc.Send[int](err, dexSel("code"))
	if domain == "NSURLErrorDomain" && code == -999 || domain == "WebKitErrorDomain" && code == 102 {
		return
	}
	w.emit("failure", nil)
}

func dexDecide(block objc.ID, allow bool) {
	policy := uintptr(0)
	if allow {
		policy = 1
	}
	dexInvokeBlock(block, policy)
}

// Objective-C supplied this block. objc.Block.Invoke works only on Go blocks.
func dexInvokeBlock(block objc.ID, argument uintptr) {
	type blockHeader struct {
		_      uintptr // isa
		_, _   int32   // flags, reserved
		invoke uintptr
	}
	header := objc.Send[*blockHeader](block, dexSel("self"))
	purego.SyscallN(header.invoke, uintptr(block), argument)
}

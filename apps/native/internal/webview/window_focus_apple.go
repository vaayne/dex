//go:build darwin && !tvos && !watchos

package webview

import (
	"sync"

	"github.com/ebitengine/purego/objc"
)

// Only AppKit's main thread uses this map. The component adds the entry once
// it owns a WebView and removes it before dismantling the view.
var dexFocusContainers = map[objc.ID]*dexAppleWebView{}

var dexFocusContainerClass = sync.OnceValues(func() (objc.Class, error) {
	return objc.RegisterClass("DexWorkspaceFocusContainer", objc.GetClass("NSView"), nil, nil, []objc.MethodDef{
		{Cmd: dexSel("viewDidMoveToWindow"), Fn: func(self objc.ID, cmd objc.SEL) {
			self.SendSuper(cmd)
			if page := dexFocusContainers[self]; page != nil {
				page.observeWindow(self.Send(dexSel("window")))
			}
		}},
	})
})

func dexKeyWindowChanged(self objc.ID, _ objc.SEL, notification objc.ID) {
	if page := dexWebViews[self]; page != nil && page.focusWindow == notification.Send(dexSel("object")) {
		page.publishWindowFocus()
	}
}

func (w *dexAppleWebView) observeWindow(window objc.ID) {
	if w.focusWindow == window {
		return
	}
	w.stopObservingWindow()
	w.focusWindow = window
	if window != 0 {
		center := dexClass("NSNotificationCenter").Send(dexSel("defaultCenter"))
		for _, name := range []string{"NSWindowDidBecomeKeyNotification", "NSWindowDidResignKeyNotification"} {
			center.Send(dexSel("addObserver:selector:name:object:"), w.delegate, dexSel("dexKeyWindowChanged:"), dexNSString(name), window)
		}
	}
	w.publishWindowFocus()
}

func (w *dexAppleWebView) stopObservingWindow() {
	if w.focusWindow == 0 {
		return
	}
	center := dexClass("NSNotificationCenter").Send(dexSel("defaultCenter"))
	center.Send(dexSel("removeObserver:name:object:"), w.delegate, objc.ID(0), w.focusWindow)
	w.focusWindow = 0
}

func (w *dexAppleWebView) publishWindowFocus() {
	if w.focusWindow == 0 {
		w.emit("windowFocus", nil)
		return
	}
	// A panel can take key focus while Dex stays active. Read the attached
	// window, not NSApplication activity or the Web view's first responder.
	w.emit("windowFocus", objc.Send[bool](w.focusWindow, dexSel("isKeyWindow")))
}

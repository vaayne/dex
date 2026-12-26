//go:build darwin && !ios && !tvos && !watchos

package main

import (
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo/apple"
	"github.com/nsgo-dev/nsgo/core"
)

func nameMacTray(cx *core.Scope, name string) {
	// NSGo v0.7.0 leaves the accessibility label empty for an icon-only tray.
	// The native button is created asynchronously with no mounted callback.
	ctx := cx.Context()
	var find func(int)
	find = func(remaining int) {
		apple.OnMain(func() {
			if ctx.Err() != nil || nameMacStatusButton(name) || remaining == 0 {
				return
			}
			cx.Post(func() {
				cx.AfterFunc(50*time.Millisecond, func() { find(remaining - 1) })
			})
		})
	}
	find(20)
}

func nameMacStatusButton(name string) bool {
	sel := objc.RegisterName
	nsName := objc.ID(objc.GetClass("NSString")).Send(sel("stringWithUTF8String:"), name)
	buttonClass := objc.GetClass("NSStatusBarButton")
	app := objc.ID(objc.GetClass("NSApplication")).Send(sel("sharedApplication"))
	windows := app.Send(sel("windows"))
	count := sel("count")
	at := sel("objectAtIndex:")
	var nameButton func(objc.ID) bool
	nameButton = func(view objc.ID) bool {
		if objc.Send[bool](view, sel("isKindOfClass:"), buttonClass) &&
			objc.Send[bool](view.Send(sel("toolTip")), sel("isEqualToString:"), nsName) {
			view.Send(sel("setAccessibilityLabel:"), nsName)
			return true
		}
		children := view.Send(sel("subviews"))
		for i := range objc.Send[uint](children, count) {
			if nameButton(children.Send(at, i)) {
				return true
			}
		}
		return false
	}
	for i := range objc.Send[uint](windows, count) {
		if nameButton(windows.Send(at, i).Send(sel("contentView"))) {
			return true
		}
	}
	return false
}

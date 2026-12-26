//go:build !js

package main

import (
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
)

func webSurfaceOptions() []nsgo.Option { return nil }

func webSurfacePane(cx *core.Scope, props webSurfaceProps) core.Node {
	ref := new(core.Ref)
	ready := false
	pendingPath := ""
	pendingTheme := ""

	flush := func() {
		if !ready {
			return
		}
		if pendingTheme != "" {
			ref.PostMessage(pendingTheme)
			pendingTheme = ""
		}
		if pendingPath != "" {
			ref.PostMessage(pendingPath)
			pendingPath = ""
		}
	}

	cx.Effect(func() {
		if encoded, ok := encodeSurfaceNavigate(props.Path()); ok {
			pendingPath = encoded
			flush()
		}
	})

	cx.Effect(func() {
		if encoded, ok := encodeSurfaceTheme(props.Dark(), props.ChatWidth()); ok {
			pendingTheme = encoded
			flush()
		}
	})

	return core.WebView{
		Ref:    ref,
		Source: core.WebSrc(apiOrigin() + "/transcript/transcript-embed.html"),
		TestID: "dex-web-surface-webview",
		Style:  core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Width: core.Pct(100)},
		OnMessage: func(data string) {
			dispatchSurfaceEvent(data, props, func() {
				ready = true
				if encoded, ok := encodeSurfaceTheme(props.Dark(), props.ChatWidth()); ok {
					pendingTheme = encoded
				}
				if encoded, ok := encodeSurfaceNavigate(props.Path()); ok {
					pendingPath = encoded
				}
				flush()
			})
		},
	}
}

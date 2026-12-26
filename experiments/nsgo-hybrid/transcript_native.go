//go:build !js

package main

import (
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
)

func transcriptOptions() []nsgo.Option { return nil }

func transcriptPane(cx *core.Scope, props transcriptPaneProps) core.Node {
	ref := new(core.Ref)
	ready := false
	pendingFrame := ""
	pendingTheme := ""

	flush := func() {
		if !ready {
			return
		}
		if pendingTheme != "" {
			ref.PostMessage(pendingTheme)
			pendingTheme = ""
		}
		if pendingFrame != "" {
			ref.PostMessage(pendingFrame)
			pendingFrame = ""
		}
	}

	cx.Effect(func() {
		if encoded, ok := encodeTranscriptFrame(props.Frame()); ok {
			pendingFrame = encoded
			flush()
		}
	})

	cx.Effect(func() {
		if encoded, ok := encodeTranscriptTheme(props.Dark()); ok {
			pendingTheme = encoded
			flush()
		}
	})

	return core.WebView{
		Ref:    ref,
		Source: core.WebSrc(apiOrigin() + "/transcript/transcript-embed.html"),
		TestID: "dex-transcript-webview",
		Style:  core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
		OnMessage: func(data string) {
			dispatchTranscriptEvent(data, props, func() {
				ready = true
				if encoded, ok := encodeTranscriptTheme(props.Dark()); ok {
					pendingTheme = encoded
				}
				if encoded, ok := encodeTranscriptFrame(props.Frame()); ok {
					pendingFrame = encoded
				}
				flush()
			})
		},
	}
}

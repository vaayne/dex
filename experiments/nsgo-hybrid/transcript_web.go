//go:build js && wasm

package main

import (
	"syscall/js"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
)

const transcriptComponentName = "DexTranscript"

func transcriptOptions() []nsgo.Option {
	return []nsgo.Option{nsgo.Component(transcriptComponentName, newWebTranscriptComponent)}
}

type webTranscriptComponent struct {
	el       js.Value
	cx       *core.NativeContext
	handle   js.Value
	closed   bool
	eventFn  js.Func
	thenFn   js.Func
	catchFn  js.Func
	pending  []string
	hasReady bool
}

func newWebTranscriptComponent(cx *core.NativeContext) core.NativeComponent {
	doc := js.Global().Get("document")
	el := doc.Call("createElement", "div")
	el.Get("style").Set("cssText", "width:100%;height:100%;display:flex;flex-direction:column;min-height:0;overflow:hidden;")

	c := &webTranscriptComponent{el: el, cx: cx}
	c.eventFn = js.FuncOf(func(_ js.Value, args []js.Value) any {
		if c.closed || len(args) == 0 {
			return nil
		}
		if args[0].Type() == js.TypeString {
			c.cx.Emit("message", args[0].String())
		}
		return nil
	})

	mountFn := js.Global().Get("dexTranscriptMount")
	if mountFn.Type() == js.TypeFunction {
		c.mountWith(mountFn)
		return c
	}

	c.thenFn = js.FuncOf(func(_ js.Value, _ []js.Value) any {
		if c.closed {
			return nil
		}
		fn := js.Global().Get("dexTranscriptMount")
		if fn.Type() == js.TypeFunction {
			c.mountWith(fn)
		}
		return nil
	})
	c.catchFn = js.FuncOf(func(_ js.Value, args []js.Value) any {
		if !c.closed && len(args) > 0 {
			js.Global().Get("console").Call("error", "DexTranscript load failed:", args[0])
		}
		return nil
	})

	// Dynamically load the ES module directly into this page (no iframe).
	promise := js.Global().Call("eval", `import("/transcript/transcript-embed.js")`)
	promise.Call("then", c.thenFn).Call("catch", c.catchFn)
	return c
}

func (c *webTranscriptComponent) mountWith(mountFn js.Value) {
	c.handle = mountFn.Invoke(c.el, "/transcript/transcript-embed.css", c.eventFn)
	c.hasReady = true
	for _, msg := range c.pending {
		c.handle.Call("post", msg)
	}
	c.pending = nil
}

func (c *webTranscriptComponent) View() any { return c.el }

func (c *webTranscriptComponent) SetProp(string, any) {}

func (c *webTranscriptComponent) Command(name string, args any) {
	if c.closed || name != "post" {
		return
	}
	payload, ok := args.(string)
	if !ok {
		return
	}
	if !c.hasReady {
		// Keep the latest frame/theme messages bounded while the module loads.
		if len(c.pending) >= 8 {
			c.pending = append(c.pending[len(c.pending)-7:], payload)
		} else {
			c.pending = append(c.pending, payload)
		}
		return
	}
	c.handle.Call("post", payload)
}

func (c *webTranscriptComponent) Close() {
	if c.closed {
		return
	}
	c.closed = true
	if c.handle.Truthy() {
		c.handle.Call("unmount")
		c.handle = js.Undefined()
	}
	if c.eventFn.Truthy() {
		c.eventFn.Release()
	}
	if c.thenFn.Truthy() {
		c.thenFn.Release()
	}
	if c.catchFn.Truthy() {
		c.catchFn.Release()
	}
}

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
			ref.Command("post", pendingTheme)
			pendingTheme = ""
		}
		if pendingFrame != "" {
			ref.Command("post", pendingFrame)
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

	return core.Native{
		Component: transcriptComponentName,
		Ref:       ref,
		TestID:    "dex-transcript-native",
		Style:     core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
		OnEvent: func(event string, data any) {
			if event != "message" {
				return
			}
			raw, ok := data.(string)
			if !ok {
				return
			}
			dispatchTranscriptEvent(raw, props, func() {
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

//go:build js && wasm

package main

import (
	"cmp"
	"syscall/js"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
)

const (
	webSurfaceComponentName  = "DexWebSurface"
	defaultTranscriptEntryJS = "/transcript/transcript-embed.js"
	defaultTranscriptCSS     = "/transcript/transcript-embed.css"
)

func webSurfaceOptions() []nsgo.Option {
	return []nsgo.Option{nsgo.Component(webSurfaceComponentName, newWebSurfaceComponent)}
}

func readDocumentMeta(name, fallback string) string {
	doc := js.Global().Get("document")
	if !doc.Truthy() {
		return fallback
	}
	el := doc.Call("querySelector", `meta[name="`+name+`"]`)
	if !el.Truthy() {
		return fallback
	}
	return cmp.Or(el.Call("getAttribute", "content").String(), fallback)
}

type webSurfaceComponent struct {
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

func newWebSurfaceComponent(cx *core.NativeContext) core.NativeComponent {
	doc := js.Global().Get("document")
	el := doc.Call("createElement", "div")
	el.Get("style").Set("cssText", "width:100%;height:100%;display:flex;flex-direction:column;min-height:0;overflow:hidden;")

	c := &webSurfaceComponent{el: el, cx: cx}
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
			js.Global().Get("console").Call("error", "dex web surface import failed:", args[0])
		}
		return nil
	})

	entryURL := readDocumentMeta("dex-transcript-entry", defaultTranscriptEntryJS)
	// Native dynamic import loads the Shadow DOM React surface module without an iframe.
	importer := js.Global().Get("Function").New("u", "return import(u)")
	promise := importer.Invoke(entryURL)
	promise.Call("then", c.thenFn).Call("catch", c.catchFn)
	return c
}

func (c *webSurfaceComponent) mountWith(mountFn js.Value) {
	if c.closed || c.handle.Truthy() {
		return
	}
	opts := js.Global().Get("Object").New()
	opts.Set("cssHref", readDocumentMeta("dex-transcript-css", defaultTranscriptCSS))
	if docCSS := readDocumentMeta("dex-transcript-doc-css", ""); docCSS != "" {
		opts.Set("docCssHref", docCSS)
	}
	c.handle = mountFn.Invoke(c.el, opts, c.eventFn)
	c.hasReady = c.handle.Truthy()
	if c.hasReady && len(c.pending) > 0 {
		for _, payload := range c.pending {
			c.handle.Call("post", payload)
		}
		c.pending = nil
	}
}

func (c *webSurfaceComponent) View() any { return c.el }

func (c *webSurfaceComponent) SetProp(_ string, _ any) {}

func (c *webSurfaceComponent) Command(name string, args any) {
	if c.closed || name != "post" {
		return
	}
	payload, ok := args.(string)
	if !ok {
		return
	}
	if !c.hasReady {
		if len(c.pending) >= 12 {
			c.pending = append(c.pending[len(c.pending)-11:], payload)
		} else {
			c.pending = append(c.pending, payload)
		}
		return
	}
	c.handle.Call("post", payload)
}

func (c *webSurfaceComponent) Close() {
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

func webSurfacePane(cx *core.Scope, props webSurfaceProps) core.Node {
	ref := new(core.Ref)
	ready := false
	pendingPath := ""
	pendingAppearance := ""
	pendingWidth := ""
	pendingCommand := ""
	lastCommandSeq := 0

	flush := func() {
		if !ready {
			return
		}
		if pendingAppearance != "" {
			ref.Command("post", pendingAppearance)
			pendingAppearance = ""
		}
		if pendingWidth != "" {
			ref.Command("post", pendingWidth)
			pendingWidth = ""
		}
		if pendingPath != "" {
			ref.Command("post", pendingPath)
			pendingPath = ""
		}
		if pendingCommand != "" {
			ref.Command("post", pendingCommand)
			pendingCommand = ""
		}
	}

	cx.Effect(func() {
		if encoded, ok := encodeSurfaceNavigate(props.Path()); ok {
			pendingPath = encoded
			flush()
		}
	})

	cx.Effect(func() {
		appearance := ""
		if props.Appearance != nil {
			appearance = props.Appearance()
		}
		if encoded, ok := encodeSurfaceAppearance(appearance); ok {
			pendingAppearance = encoded
			flush()
		}
	})

	cx.Effect(func() {
		width := ""
		if props.ChatWidth != nil {
			width = props.ChatWidth()
		}
		if encoded, ok := encodeSurfaceChatWidth(width); ok {
			pendingWidth = encoded
			flush()
		}
	})

	cx.Effect(func() {
		if props.Command == nil {
			return
		}
		cmd := props.Command()
		if cmd.Seq == 0 || cmd.Seq == lastCommandSeq {
			return
		}
		lastCommandSeq = cmd.Seq
		if encoded, ok := encodeSurfaceCommand(cmd.Name); ok {
			pendingCommand = encoded
			flush()
		}
	})

	return core.Native{
		Component: webSurfaceComponentName,
		Ref:       ref,
		TestID:    "dex-web-surface-native",
		Style:     core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Width: core.Pct(100)},
		OnEvent: func(event string, data any) {
			if event != "message" {
				return
			}
			raw, ok := data.(string)
			if !ok {
				return
			}
			dispatchSurfaceEvent(raw, props, func() {
				ready = true
				appearance := ""
				if props.Appearance != nil {
					appearance = props.Appearance()
				}
				if encoded, ok := encodeSurfaceAppearance(appearance); ok {
					pendingAppearance = encoded
				}
				width := ""
				if props.ChatWidth != nil {
					width = props.ChatWidth()
				}
				if encoded, ok := encodeSurfaceChatWidth(width); ok {
					pendingWidth = encoded
				}
				if encoded, ok := encodeSurfaceNavigate(props.Path()); ok {
					pendingPath = encoded
				}
				flush()
			})
		},
	}
}

//go:build js && wasm

package main

import (
	"context"
	"fmt"
	"syscall/js"

	"github.com/nsgo-dev/nsgo/web"
)

func apiOrigin() string {
	return js.Global().Get("location").Get("origin").String()
}

func loadTimingsSummary() string {
	t := web.LoadTimings()
	if t.MainStart <= 0 {
		return ""
	}
	return fmt.Sprintf("Wasm %dms (compile %dms)", t.MainStart.Milliseconds(), (t.CompileEnd - t.ResponseEnd).Milliseconds())
}

func openEventSource(ctx context.Context, url string, events []string, handler func(kind string, data string), onErr func()) {
	es := js.Global().Get("EventSource").New(url)
	funcs := make([]js.Func, 0, len(events)+1)

	for _, name := range events {
		eventName := name
		fn := js.FuncOf(func(_ js.Value, args []js.Value) any {
			if ctx.Err() != nil || len(args) == 0 {
				return nil
			}
			data := args[0].Get("data")
			if data.Type() == js.TypeString {
				handler(eventName, data.String())
			}
			return nil
		})
		funcs = append(funcs, fn)
		es.Call("addEventListener", eventName, fn)
	}

	if onErr != nil {
		errFn := js.FuncOf(func(_ js.Value, _ []js.Value) any {
			if ctx.Err() == nil {
				onErr()
			}
			return nil
		})
		funcs = append(funcs, errFn)
		es.Set("onerror", errFn)
	}

	go func() {
		<-ctx.Done()
		es.Call("close")
		for _, fn := range funcs {
			fn.Release()
		}
	}()
}

func (c *apiClient) StreamTranscript(ctx context.Context, botID string, sessionID int64, onEvent func(kind string, raw []byte), onError func(error)) {
	url := c.origin + sessionAPIPath(botID, sessionID) + "/events"
	openEventSource(ctx, url, []string{"snapshot", "run", "item", "append"}, func(kind, data string) {
		onEvent(kind, []byte(data))
	}, func() {
		if onError != nil {
			onError(nil)
		}
	})
}

func (c *apiClient) StreamChanges(ctx context.Context, onReady func(), onInvalidate func()) {
	url := c.origin + "/api/events/stream"
	openEventSource(ctx, url, []string{"ready", "invalidate"}, func(kind, _ string) {
		switch kind {
		case "ready":
			onReady()
		case "invalidate":
			onInvalidate()
		}
	}, nil)
}

package webview

import (
	"encoding/json/v2"
	"net/http"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/vaayne/dex/apps/native/internal/bridge"
	"github.com/vaayne/dex/apps/web"
)

const dexShellComponent = "DexShellWebView"

// ShellHandler returns the offline local-only handler for workspace connection,
// sign-in, switcher, and Quick Ask notice surfaces.
func ShellHandler() http.Handler {
	return web.ShellHandler()
}

// ShellView renders the shared Web workspace access UI inside an isolated
// local-only WebView (or headless core.Native under nsgotest).
// stateJSON is read inside PropsFunc so reactive updates push state in place
// without unmounting the WebView or dropping typed input/focus.
// Stored tokens MUST NEVER be included in stateJSON.
func ShellView(cx *core.Scope, testID string, stateJSON func() string, onMessage func(raw string)) core.Node {
	active := true
	ref := new(core.Ref)
	local := bridge.New(ShellHandler())
	ctx := cx.Context()
	send := func(command string, value any) {
		cx.Post(func() {
			if active {
				ref.Command(command, value)
			}
		})
	}
	unregister := registerShellInstance(testID, send)
	cx.Cleanup(func() {
		active = false
		unregister()
	})
	return core.Native{
		Component: dexShellComponent,
		PropsFunc: func() map[string]any {
			return map[string]any{"state": stateJSON(), "dark": cx.Dark()}
		},
		Ref:    ref,
		TestID: testID,
		Style:  core.Style{FlexGrow: 1},
		OnEvent: func(event string, data any) {
			if !active {
				return
			}
			switch event {
			case "attached":
				onShellAttached(testID)
			case "profileCleared":
				if raw, ok := data.(string); ok {
					onShellProfileCleared(raw)
				}
			case "localStatic":
				if raw, ok := data.(string); ok {
					local.HandleMessage(ctx, raw, true, send)
				}
			case "shellMessage":
				if raw, ok := data.(string); ok && onMessage != nil {
					onMessage(raw)
				}
			}
		},
	}
}

// MarshalShellState encodes a state snapshot sent to the local shell surface.
func MarshalShellState(state any) string {
	data, err := json.Marshal(state)
	if err != nil {
		return "{}"
	}
	return string(data)
}

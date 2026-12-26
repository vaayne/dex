//go:build !js

package main

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

// webSurfacePane on native targets will be wired onto DexWorkspaceWebView in Layer 5.
func webSurfacePane(_ *core.Scope, _ webSurfaceProps) core.Node {
	return core.View{TestID: "dex-web-surface-placeholder", Style: ui.FillRest}
}

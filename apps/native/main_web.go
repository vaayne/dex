//go:build js && wasm

package main

import (
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
)

func main() {
	nsgo.Run(root, webSurfaceOptions()...)
}

func root(cx *core.Scope) core.Node {
	return unifiedShell(cx, &workspaceClient{})
}

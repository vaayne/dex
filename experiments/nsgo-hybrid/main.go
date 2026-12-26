package main

import (
	"runtime"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
)

func main() {
	opts := []nsgo.Option{
		nsgo.WindowSize(1200, 800),
		nsgo.WindowConstraints(core.WindowConstraints{MinWidth: 720, MinHeight: 480}),
	}
	if runtime.GOOS == "darwin" {
		// Leave the title bar to ui.SidebarShell (48pt) so traffic lights align
		// cleanly with the sidebar toggle and window chrome shows vibrancy.
		opts = append(opts, nsgo.WindowMaterial(core.WindowMaterialSidebar))
	}
	opts = append(opts, webSurfaceOptions()...)
	nsgo.Run(root, opts...)
}

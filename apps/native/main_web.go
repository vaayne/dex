//go:build js && wasm

package main

import (
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/vaayne/dex/apps/native/locales"
)

func main() {
	nsgo.Run(root)
}

func root(cx *core.Scope) core.Node {
	cx.SetTheme(dexTheme())
	ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchAuto, Compact: ui.CompactOff})
	_, _ = nativeAppearance(cx)
	sizes := shellSizes(cx)
	colors := ui.ColorsOf(cx)
	return core.View{
		TestID: "dex-web-root",
		Style: core.Style{
			FlexGrow:       1,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			Padding:        core.All(24),
		},
		StyleFunc: func() core.Style {
			return core.Style{Background: cx.Palette().Background}
		},
		Children: []core.Node{
			core.Text{
				Content:   locales.Loading(cx),
				Style:     core.Style{FontSize: sizes.Body, FontWeight: ui.Medium},
				StyleFunc: ui.Colored(colors.Muted),
			},
		},
	}
}

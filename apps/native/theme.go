package main

import (
	"github.com/nsgo-dev/nsgo/core"
	teapot "github.com/recally-io/dex/apps/native/internal/theme"
)

func touchPlatform(cx *core.Scope) bool {
	return cx.Env().OS() == core.OSIOS || cx.Env().OS() == core.OSAndroid
}

func shellSizes(cx *core.Scope) teapot.Sizes {
	if touchPlatform(cx) {
		return teapot.Touch()
	}
	return teapot.Pointer()
}

func dexTheme() *core.Theme {
	theme := core.DefaultTheme().Clone()
	applyTeapot(&theme.Light, teapot.Light())
	applyTeapot(&theme.Dark, teapot.Dark())
	// Keep the connection field edge stronger than the dark divider.
	theme.Dark.SetColor("fieldBorder", theme.Dark.Text.Faded(0.17).Over(theme.Dark.Surface))
	return theme
}

func applyTeapot(p *core.Palette, c teapot.Colors) {
	p.Background = core.RGB(c.Background)
	p.SetColor("sidebar", core.RGB(c.Sidebar))
	p.Surface = core.RGB(c.Card)
	p.Border = core.RGB(c.Border)
	p.Text, p.TextMuted = core.RGB(c.Foreground), core.RGB(c.MutedForeground)
	p.Accent, p.AccentText = core.RGB(c.Primary), core.RGB(c.PrimaryForeground)
	p.Danger, p.Warning, p.Success = core.RGB(c.Red), core.RGB(c.Orange), core.RGB(c.Green)
	p.SetColor("dangerSolid", core.RGB(c.RedSolid))
	p.SetColor("warningSolid", core.RGB(c.OrangeSolid))
	p.SetColor("successSolid", core.RGB(c.GreenSolid))
	p.SetColor("blueSolid", core.RGB(c.BlueSolid))
	p.Focus = core.RGB(c.Ring)

	p.SurfaceHover = core.RGB(c.Accent)
	p.SurfacePressed = p.Text.Faded(0.08).Over(p.SurfaceHover)
	p.AccentHover = core.RGB(c.PrimaryHover)
	p.AccentPressed = core.RGB(c.PrimaryPressed)
	p.Selection = p.Accent.Faded(0.22)
	p.Scrollbar = p.Text.Faded(0.30)
	p.SetColor("popover", core.RGB(c.Popover))
	p.SetColor("overlay", core.RGBA(c.Overlay, c.OverlayAlpha))
	p.SetColor("overlaySoft", core.RGBA(c.OverlaySoft, c.OverlaySoftAlpha))
	p.SetColor("overlayStrong", core.RGBA(c.OverlayStrong, c.OverlayStrongAlpha))
	p.SetColor("field", p.Surface)
	p.SetColor("fieldBorder", core.RGB(c.Input))
	p.SetColor("faint", p.TextMuted)
	// NSGo's ui buttons read info for their keyboard focus ring.
	p.SetColor("info", p.Focus)
}

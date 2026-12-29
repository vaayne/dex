package main

import (
	"github.com/nsgo-dev/nsgo/core"
	tokens "github.com/vaayne/dex/apps/native/internal/theme"
)

func touchPlatform(cx *core.Scope) bool {
	return cx.Env().OS() == core.OSIOS || androidPlatform(cx)
}

func androidPlatform(cx *core.Scope) bool {
	return cx.Env().OS() == core.OSAndroid
}

func shellSizes(cx *core.Scope) tokens.Sizes {
	if touchPlatform(cx) {
		sizes := tokens.Touch()
		if androidPlatform(cx) {
			sizes.Target = 48
		}
		return sizes
	}
	return tokens.Pointer()
}

func dexTheme() *core.Theme {
	theme := core.DefaultTheme().Clone()
	applyThemeTokens(&theme.Light, tokens.Light())
	applyThemeTokens(&theme.Dark, tokens.Dark())
	// Keep the connection field edge stronger than the dark divider.
	theme.Dark.SetColor("fieldBorder", theme.Dark.Text.Faded(0.17).Over(theme.Dark.Surface))
	return theme
}

func applyThemeTokens(p *core.Palette, c tokens.Colors) {
	p.Background = core.RGB(c.Background)
	p.SetColor("sidebar", core.RGB(c.Sidebar))
	p.SetColor("sidebarAccent", core.RGB(c.SidebarAccent))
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

func colorStyle(color func() core.Color) func() core.Style {
	return func() core.Style { return core.Style{Color: color()} }
}

func shellIcon(svg func() *core.SVG, size core.Points, color func() core.Color) core.Icon {
	return core.Icon{
		SVG:       svg(),
		Style:     core.Style{Width: core.Pt(size), Height: core.Pt(size)},
		StyleFunc: colorStyle(color),
	}
}

func labelText(content func() string, size core.Points, weight core.FontWeight, color func() core.Color) core.Text {
	return core.Text{
		ContentFunc: content,
		Style:       core.Style{FontSize: size, FontWeight: weight},
		StyleFunc:   colorStyle(color),
	}
}

package main

import (
	"github.com/nsgo-dev/nsgo/core"
	teapot "github.com/recally-io/dex/apps/native/internal/theme"
)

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
	p.Surface = core.RGB(c.Card)
	p.Border = core.RGB(c.Border)
	p.Text, p.TextMuted = core.RGB(c.Foreground), core.RGB(c.MutedForeground)
	p.Accent, p.AccentText = core.RGB(c.Primary), core.RGB(c.PrimaryForeground)
	p.Danger, p.Warning, p.Success = core.RGB(c.Red), core.RGB(c.Orange), core.RGB(c.Green)
	p.Focus = core.RGB(c.Ring)

	p.SurfaceHover = core.RGB(c.Accent)
	p.SurfacePressed = p.Text.Faded(0.08).Over(p.SurfaceHover)
	// Move the fill away from the button label's tone, not toward it.
	p.AccentHover = p.Text.Faded(0.06).Over(p.Accent)
	p.AccentPressed = p.Text.Faded(0.14).Over(p.Accent)
	p.Selection = p.Accent.Faded(0.22)
	p.Scrollbar = p.Text.Faded(0.30)
	p.SetColor("popover", core.RGB(c.Popover))
	p.SetColor("field", p.Surface)
	p.SetColor("fieldBorder", core.RGB(c.Input))
	p.SetColor("faint", p.TextMuted)
	// NSGo's ui buttons read info for their keyboard focus ring.
	p.SetColor("info", p.Focus)
}

package main

import "github.com/nsgo-dev/nsgo/core"

// dexTheme mirrors the teapot tokens in apps/web/src/styles.css by hand. Each field names its web
// token: Background is --background, Surface is --card, SurfaceHover is --accent, SurfacePressed is
// a step darker than --accent, Border is --border, Text is --foreground, TextMuted is
// --muted-foreground, Accent and Focus are --primary, AccentText is --primary-foreground. Change
// both when a token changes.
func dexTheme() *core.Theme {
	theme := core.DefaultTheme().Clone()
	theme.Light = core.Palette{
		Background:     core.RGB(0xfef9f4),
		Surface:        core.RGB(0xffffff),
		SurfaceHover:   core.RGB(0xfce7d3),
		SurfacePressed: core.RGB(0xf6dcc7),
		Border:         core.RGB(0xeeded1),
		Text:           core.RGB(0x372b26),
		TextMuted:      core.RGB(0x75655c),
		Accent:         core.RGB(0xbe5128),
		AccentHover:    core.RGB(0xcc5e35),
		AccentPressed:  core.RGB(0xad4216),
		AccentText:     core.RGB(0xfffbf5),
		Danger:         core.RGB(0xc4242a),
		Warning:        core.RGB(0xb45309),
		Success:        core.RGB(0x2e7d32),
		Focus:          core.RGB(0xbe5128),
		Colors:         theme.Light.Colors,
	}
	theme.Dark = core.Palette{
		Background:     core.RGB(0x1f1916),
		Surface:        core.RGB(0x2a221e),
		SurfaceHover:   core.RGB(0x402e25),
		SurfacePressed: core.RGB(0x4a392f),
		Border:         core.RGB(0x403530),
		Text:           core.RGB(0xefe6dd),
		TextMuted:      core.RGB(0xb7a89b),
		Accent:         core.RGB(0xe67e54),
		AccentHover:    core.RGB(0xef8d67),
		AccentPressed:  core.RGB(0xd46e45),
		AccentText:     core.RGB(0x1e130e),
		Danger:         core.RGB(0xe5566f),
		Warning:        core.RGB(0xe0a25a),
		Success:        core.RGB(0x3fc07a),
		Focus:          core.RGB(0xe67e54),
		Colors:         theme.Dark.Colors,
	}
	for _, p := range []*core.Palette{&theme.Light, &theme.Dark} {
		p.Selection = p.Accent.Faded(0.22)
		p.Scrollbar = p.Text.Faded(0.30)
		p.SetColor("field", p.Surface)
		p.SetColor("fieldBorder", p.Border)
		p.SetColor("faint", p.TextMuted)
		// NSGo's ui buttons read info for their keyboard focus ring.
		p.SetColor("info", p.Focus)
	}
	theme.Dark.SetColor("fieldBorder", core.RGBA(0xffffff, 0.15))
	return theme
}

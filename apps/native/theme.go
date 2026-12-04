package main

import "github.com/nsgo-dev/nsgo/core"

// dexTheme uses sRGB values from the teapot theme in apps/web/src/styles.css.
// Keep these values and the WebView launch colors in sync with the web theme.
func dexTheme() *core.Theme {
	theme := core.DefaultTheme().Clone()
	theme.Light = core.Palette{
		Background:     core.RGB(0xfcfaf6),
		Surface:        core.RGB(0xffffff),
		SurfaceHover:   core.RGB(0xeee7db),
		SurfacePressed: core.RGB(0xe3dbce),
		Border:         core.RGB(0xe5e1d9),
		Text:           core.RGB(0x2d2823),
		TextMuted:      core.RGB(0x6e6860),
		Accent:         core.RGB(0x327957),
		AccentHover:    core.RGB(0x3e8562),
		AccentPressed:  core.RGB(0x216a49),
		AccentText:     core.RGB(0xfffbf4),
		Danger:         core.RGB(0xc4242a),
		Warning:        core.RGB(0xb45309),
		Success:        core.RGB(0x2e7d32),
		Focus:          core.RGB(0x327957),
		Colors:         theme.Light.Colors,
	}
	theme.Dark = core.Palette{
		Background:     core.RGB(0x1a1814),
		Surface:        core.RGB(0x24211d),
		SurfaceHover:   core.RGB(0x352f28),
		SurfacePressed: core.RGB(0x3f3a32),
		Border:         core.RGB(0x383530),
		Text:           core.RGB(0xebe7e0),
		TextMuted:      core.RGB(0xaaa49a),
		Accent:         core.RGB(0x76bd97),
		AccentHover:    core.RGB(0x83caa4),
		AccentPressed:  core.RGB(0x64aa85),
		AccentText:     core.RGB(0x0e1913),
		Danger:         core.RGB(0xe5566f),
		Warning:        core.RGB(0xe0a25a),
		Success:        core.RGB(0x3fc07a),
		Focus:          core.RGB(0x76bd97),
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

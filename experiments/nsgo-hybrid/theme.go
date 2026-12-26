package main

import "github.com/nsgo-dev/nsgo/core"

// dexColors mirrors apps/native/internal/theme/tokens_gen.go (generated from
// apps/web/theme/tokens.json) because apps/native/internal is package-scoped.
type dexColors struct {
	Sidebar            uint32
	Background         uint32
	Foreground         uint32
	Card               uint32
	Popover            uint32
	Accent             uint32
	Border             uint32
	Input              uint32
	MutedForeground    uint32
	Primary            uint32
	PrimaryForeground  uint32
	Ring               uint32
	Red                uint32
	Orange             uint32
	Green              uint32
	GreenSolid         uint32
	OrangeSolid        uint32
	RedSolid           uint32
	Overlay            uint32
	OverlayAlpha       float32
	OverlaySoft        uint32
	OverlaySoftAlpha   float32
	BlueSolid          uint32
	OverlayStrong      uint32
	OverlayStrongAlpha float32
	PrimaryHover       uint32
	PrimaryPressed     uint32
}

func lightColors() dexColors {
	return dexColors{
		Sidebar:            0xf2f0e7,
		Background:         0xeae6db,
		Foreground:         0x3b352b,
		Card:               0xfaf9f2,
		Popover:            0xfdfdfc,
		Accent:             0xeae6db,
		Border:             0xd8d0bf,
		Input:              0xcbc0aa,
		MutedForeground:    0x71624b,
		Primary:            0xd13415,
		PrimaryForeground:  0xfdfdfc,
		Ring:               0xd13415,
		Red:                0xcb1d63,
		Orange:             0x4f3422,
		Green:              0x1d3b31,
		GreenSolid:         0x29a383,
		OrangeSolid:        0xffc53d,
		RedSolid:           0xe93d82,
		Overlay:            0x000000,
		OverlayAlpha:       0.3,
		OverlaySoft:        0x000000,
		OverlaySoftAlpha:   0.05,
		BlueSolid:          0x0090ff,
		OverlayStrong:      0x000000,
		OverlayStrongAlpha: 0.4,
		PrimaryHover:       0x5c271f,
		PrimaryPressed:     0x5c271f,
	}
}

func darkColors() dexColors {
	return dexColors{
		Sidebar:            0x121211,
		Background:         0x1b1a17,
		Foreground:         0xe8e2d9,
		Card:               0x24231f,
		Popover:            0x2d2b26,
		Accent:             0x2d2b26,
		Border:             0x444039,
		Input:              0x544f46,
		MutedForeground:    0xcbb99f,
		Primary:            0xec6142,
		PrimaryForeground:  0x121211,
		Ring:               0xec6142,
		Red:                0xff92ad,
		Orange:             0xffca16,
		Green:              0x1fd8a4,
		GreenSolid:         0x29a383,
		OrangeSolid:        0xffc53d,
		RedSolid:           0xe93d82,
		Overlay:            0x000000,
		OverlayAlpha:       0.3,
		OverlaySoft:        0xffffff,
		OverlaySoftAlpha:   0.05,
		BlueSolid:          0x0090ff,
		OverlayStrong:      0x000000,
		OverlayStrongAlpha: 0.4,
		PrimaryHover:       0xff977d,
		PrimaryPressed:     0xe54d2e,
	}
}

func dexTheme() *core.Theme {
	theme := core.DefaultTheme().Clone()
	applyThemeTokens(&theme.Light, lightColors())
	applyThemeTokens(&theme.Dark, darkColors())
	theme.Dark.SetColor("fieldBorder", theme.Dark.Text.Faded(0.17).Over(theme.Dark.Surface))
	return theme
}

func applyThemeTokens(p *core.Palette, c dexColors) {
	// Match the inset card canvas with Transcript's bg-card so header,
	// transcript, and composer share one seamless warm paper surface.
	p.Background = core.RGB(c.Card)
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
	p.SetColor("info", p.Focus)
}

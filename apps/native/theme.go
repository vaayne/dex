package main

import (
	"github.com/nsgo-dev/nsgo/core"
	teapot "github.com/recally-io/dex/apps/native/internal/theme"
)

func touchPlatform(cx *core.Scope) bool {
	return cx.Env().OS() == core.OSIOS || cx.Env().OS() == core.OSAndroid
}

// iphoneNav reports the iPhone phone layout, where HIG navigation replaces
// the desktop sidebar and breadcrumbs with a navigation stack: one title,
// a leading Back, and trailing icon actions at 44pt targets.
func iphoneNav(cx *core.Scope) bool {
	return cx.Env().OS() == core.OSIOS && windowLayoutTier(cx.Env().Window()) == tierMobile
}

// showSidebarDrawer reports whether the desktop-style sidebar drawer is
// mounted. Only iPhone excludes it; iPad, Android, and macOS keep their
// existing drawer path. It keys on the device idiom, not the window tier,
// so resizing a window never flips the mount and remounts the warm canvas.
func showSidebarDrawer(cx *core.Scope) bool {
	env := cx.Env()
	return env.OS() != core.OSIOS || env.Idiom() != core.IdiomPhone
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
	p.Focus = core.RGB(c.Ring)

	p.SurfaceHover = core.RGB(c.Accent)
	p.SurfacePressed = p.Text.Faded(0.08).Over(p.SurfaceHover)
	p.AccentHover = core.RGB(c.PrimaryHover)
	p.AccentPressed = core.RGB(c.PrimaryPressed)
	p.Selection = p.Accent.Faded(0.22)
	p.Scrollbar = p.Text.Faded(0.30)
	p.SetColor("popover", core.RGB(c.Popover))
	p.SetColor("field", p.Surface)
	p.SetColor("fieldBorder", core.RGB(c.Input))
	p.SetColor("faint", p.TextMuted)
	// NSGo's ui buttons read info for their keyboard focus ring.
	p.SetColor("info", p.Focus)
}

package main

import (
	"github.com/nsgo-dev/nsgo/core"
	tokens "github.com/recally-io/dex/apps/native/internal/theme"
)

func touchPlatform(cx *core.Scope) bool {
	return cx.Env().OS() == core.OSIOS || androidPlatform(cx)
}

func androidPlatform(cx *core.Scope) bool {
	return cx.Env().OS() == core.OSAndroid
}

// stackNavigation covers platforms whose chat header keeps a stack title and
// a More menu instead of the desktop breadcrumb.
func stackNavigation(cx *core.Scope) bool {
	return touchPlatform(cx) || cx.Env().OS() == core.OSMacOS
}

// workspaceSidebar reports whether the platform uses the workspace sidebar.
// It is false only for iPhone, which navigates with tabs and a stack.
func workspaceSidebar(cx *core.Scope) bool {
	return stackNavigation(cx) && showSidebarDrawer(cx)
}

func iphoneNav(cx *core.Scope) bool {
	return !showSidebarDrawer(cx) && phoneNav(cx)
}

func phoneNav(cx *core.Scope) bool {
	return (androidPlatform(cx) || !showSidebarDrawer(cx)) && windowLayoutTier(cx.Env().Window()) == tierMobile
}

// largeHeaderText reports that the header needs the large-text layout: one
// wrapping title instead of the compact two-line stack.
func largeHeaderText(cx *core.Scope) bool {
	return (iphoneNav(cx) || androidPlatform(cx)) && cx.Env().FontScale() > 1.2
}

// showSidebarDrawer reports whether the desktop-style sidebar drawer is
// mounted. Only iPhone excludes it; iPad, Android, and macOS keep their
// existing drawer path. It keys on the device idiom, not the window tier,
// so resizing a window never flips the mount and remounts the warm canvas.
func showSidebarDrawer(cx *core.Scope) bool {
	env := cx.Env()
	return env.OS() != core.OSIOS || env.Idiom() != core.IdiomPhone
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

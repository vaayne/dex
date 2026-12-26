package bot

import "github.com/vaayne/dex/internal/bloub"

// RenderBloubPNG renders a static antialiased PNG fallback for a BloubAvatar.
// Used for native surfaces (iOS Live Activity / Widget) and embedded static fallbacks
// where SVG animations are unavailable.
func RenderBloubPNG(spec BloubAvatar, size int) ([]byte, error) {
	return bloub.RenderPNG(spec, size)
}

package webview

import (
	"math"
	"strconv"
	"strings"
)

// PreviewRect is a rectangle in workspace viewport points with a top-left origin.
type PreviewRect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

func (r PreviewRect) valid() bool {
	for _, v := range [...]float64{r.X, r.Y, r.Width, r.Height} {
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > 1e7 {
			return false
		}
	}
	return r.Width > 0 && r.Height > 0
}

func (r PreviewRect) intersect(other PreviewRect) PreviewRect {
	x, y := max(r.X, other.X), max(r.Y, other.Y)
	return PreviewRect{x, y, min(r.X+r.Width, other.X+other.Width) - x, min(r.Y+r.Height, other.Y+other.Height) - y}
}

// PreviewUpdate is an internal command from the native workspace, never from Artifact HTML.
type PreviewUpdate struct {
	Frame PreviewRect
	Clip  *PreviewRect
	Body  []byte
	Reset bool
}

// previewLayout keeps the page at full size while clipping its visible native container.
func previewLayout(frame PreviewRect, clip *PreviewRect, width, height float64, flipped bool) (PreviewRect, PreviewRect, bool) {
	if !frame.valid() || clip == nil || !clip.valid() {
		return PreviewRect{}, PreviewRect{}, false
	}
	visible := frame.intersect(*clip).intersect(PreviewRect{Width: width, Height: height})
	if !visible.valid() {
		return PreviewRect{}, PreviewRect{}, false
	}
	page := PreviewRect{frame.X - visible.X, frame.Y - visible.Y, frame.Width, frame.Height}
	if !flipped {
		page.Y = visible.Height - page.Y - page.Height
		visible.Y = height - visible.Y - visible.Height
	}
	return visible, page, true
}

// iosPreviewSupported requires the first WebKit release with the public file picker veto.
func iosPreviewSupported(version string) bool {
	parts := strings.Split(version, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return false
	}
	for _, part := range parts {
		if part == "" || strings.ContainsFunc(part, func(r rune) bool { return r < '0' || r > '9' }) {
			return false
		}
	}
	major, majorErr := strconv.Atoi(parts[0])
	minor, minorErr := strconv.Atoi(parts[1])
	return majorErr == nil && minorErr == nil && (major > 18 || major == 18 && minor >= 4)
}

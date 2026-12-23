package bot

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

type bloubCharacterVisual struct {
	shape string
	fill  color.NRGBA
	eyes  [2]bloubEyeSpec
}

type bloubEyeSpec struct {
	cx, cy float64 // center in normalized [-1, 1] body coordinates
	rx, ry float64 // radii in normalized body coordinates
	tilt   float64 // rotation in radians
}

var bloubPaletteRGB = map[string]color.NRGBA{
	"ink":       {R: 0x0a, G: 0x0a, B: 0x0c, A: 0xff},
	"brown":     {R: 0x8b, G: 0x5e, B: 0x3c, A: 0xff},
	"red":       {R: 0xe8, G: 0x48, B: 0x3f, A: 0xff},
	"orange":    {R: 0xf0, G: 0x8a, B: 0x24, A: 0xff},
	"amber":     {R: 0xf0, G: 0xb4, B: 0x29, A: 0xff},
	"green":     {R: 0x3e, G: 0xcf, B: 0x8e, A: 0xff},
	"turquoise": {R: 0x2f, G: 0xbf, B: 0xa0, A: 0xff},
	"blue":      {R: 0x3b, G: 0x93, B: 0xf0, A: 0xff},
	"purple":    {R: 0x8b, G: 0x5c, B: 0xf6, A: 0xff},
	"pink":      {R: 0xe1, G: 0x52, B: 0xb0, A: 0xff},
	"gray":      {R: 0xa3, G: 0xa3, B: 0xa3, A: 0xff},
	"cream":     {R: 0xf1, G: 0xef, B: 0xe9, A: 0xff},
}

var bloubCharacterVisuals = map[string]bloubCharacterVisual{
	"nexo": {
		shape: "squircle",
		fill:  color.NRGBA{R: 0xe4, G: 0x52, B: 0x06, A: 0xff},
		eyes: [2]bloubEyeSpec{
			{cx: -0.25, cy: -0.06, rx: 0.11, ry: 0.21, tilt: -0.45},
			{cx: 0.25, cy: -0.06, rx: 0.11, ry: 0.21, tilt: 0.55},
		},
	},
	"vita": {
		shape: "hexagon",
		fill:  color.NRGBA{R: 0x22, G: 0xc3, B: 0x77, A: 0xff},
		eyes: [2]bloubEyeSpec{
			{cx: -0.26, cy: -0.02, rx: 0.13, ry: 0.23, tilt: 0.05},
			{cx: 0.26, cy: 0.02, rx: 0.22, ry: 0.08, tilt: -0.07},
		},
	},
	"cloe": {
		shape: "triangle",
		fill:  color.NRGBA{R: 0xdf, G: 0x29, B: 0x86, A: 0xff},
		eyes: [2]bloubEyeSpec{
			{cx: -0.24, cy: 0.10, rx: 0.16, ry: 0.08, tilt: 0.45},
			{cx: 0.24, cy: 0.10, rx: 0.16, ry: 0.08, tilt: -0.45},
		},
	},
	"malu": {
		shape: "circle",
		fill:  color.NRGBA{R: 0x9a, G: 0x55, B: 0xef, A: 0xff},
		eyes: [2]bloubEyeSpec{
			{cx: -0.23, cy: -0.02, rx: 0.12, ry: 0.21, tilt: -0.05},
			{cx: 0.24, cy: 0.02, rx: 0.11, ry: 0.11, tilt: 0},
		},
	},
	"yoshi": {
		shape: "capsule",
		fill:  color.NRGBA{R: 0xe9, G: 0x47, B: 0x41, A: 0xff},
		eyes: [2]bloubEyeSpec{
			{cx: -0.26, cy: 0.02, rx: 0.15, ry: 0.09, tilt: 0.3},
			{cx: 0.26, cy: 0.02, rx: 0.15, ry: 0.09, tilt: -0.3},
		},
	},
	"fred": {
		shape: "hexagon",
		fill:  color.NRGBA{R: 0xef, G: 0xb4, B: 0x28, A: 0xff},
		eyes: [2]bloubEyeSpec{
			{cx: -0.28, cy: -0.04, rx: 0.18, ry: 0.20, tilt: 0},
			{cx: 0.28, cy: -0.04, rx: 0.18, ry: 0.20, tilt: 0},
		},
	},
}

var defaultBloubEyes = [2]bloubEyeSpec{
	{cx: -0.24, cy: -0.04, rx: 0.12, ry: 0.19, tilt: 0},
	{cx: 0.24, cy: -0.04, rx: 0.12, ry: 0.19, tilt: 0},
}

// RenderBloubPNG renders a static antialiased PNG fallback for a BloubAvatar.
// Used for native surfaces (iOS Live Activity / Widget) and embedded static fallbacks
// where SVG animations are unavailable.
func RenderBloubPNG(spec BloubAvatar, size int) ([]byte, error) {
	if size <= 0 {
		size = 34
	}
	shape := spec.Shape
	fill, ok := bloubPaletteRGB[spec.Color]
	if !ok {
		fill = bloubPaletteRGB["ink"]
	}
	eyes := defaultBloubEyes
	if spec.Character != "" {
		if visual, exists := bloubCharacterVisuals[spec.Character]; exists {
			shape = visual.shape
			fill = visual.fill
			eyes = visual.eyes
		}
	}
	if shape == "" {
		shape = "circle"
	}

	// Choose high-contrast eyes: dark eyes on cream, bright off-white on all darker bodies.
	eyeColor := color.NRGBA{R: 0xf9, G: 0xf9, B: 0xf9, A: 0xff}
	if spec.Color == "cream" && spec.Character == "" {
		eyeColor = color.NRGBA{R: 0x16, G: 0x16, B: 0x1a, A: 0xff}
	}
	plush := spec.Style == "plush"

	// 4x4 supersampling produces crisp edges at 20px and 34px without extra dependencies.
	const samples = 4
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	invSize := 2.0 / float64(size)
	for py := range size {
		for px := range size {
			var sumR, sumG, sumB, sumA float64
			for sy := range samples {
				y := (float64(py)+(float64(sy)+0.5)/float64(samples))*invSize - 1.0
				for sx := range samples {
					x := (float64(px)+(float64(sx)+0.5)/float64(samples))*invSize - 1.0
					// Map into slightly padded body space so rounded silhouettes never clip.
					bx, by := x*1.12, y*1.12
					if !insideBloubShape(shape, bx, by) {
						continue
					}
					c := fill
					if plush {
						c = shadePlush(fill, bx, by)
					}
					if insideBloubEye(eyes[0], bx, by) || insideBloubEye(eyes[1], bx, by) {
						c = eyeColor
					}
					sumR += float64(c.R)
					sumG += float64(c.G)
					sumB += float64(c.B)
					sumA += 255.0
				}
			}
			if sumA == 0 {
				continue
			}
			alpha := sumA / float64(samples*samples)
			img.SetNRGBA(px, py, color.NRGBA{
				R: clampByte(sumR / (sumA / 255.0)),
				G: clampByte(sumG / (sumA / 255.0)),
				B: clampByte(sumB / (sumA / 255.0)),
				A: clampByte(alpha),
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func shadePlush(base color.NRGBA, x, y float64) color.NRGBA {
	// Soft upper-left diffuse highlight and subtle lower-right shading for a tactile plush look.
	dx, dy := x+0.32, y+0.36
	dist := math.Sqrt(dx*dx + dy*dy)
	highlight := math.Max(0, 1.0-dist*0.85) * 0.24
	edgeShade := math.Max(0, (math.Sqrt(x*x+y*y)-0.55)*0.45)
	factor := 1.0 - edgeShade
	r := float64(base.R)*factor + (255.0-float64(base.R))*highlight
	g := float64(base.G)*factor + (255.0-float64(base.G))*highlight
	b := float64(base.B)*factor + (255.0-float64(base.B))*highlight
	return color.NRGBA{R: clampByte(r), G: clampByte(g), B: clampByte(b), A: 0xff}
}

func insideBloubEye(e bloubEyeSpec, x, y float64) bool {
	dx, dy := x-e.cx, y-e.cy
	if e.tilt != 0 {
		c, s := math.Cos(-e.tilt), math.Sin(-e.tilt)
		dx, dy = dx*c-dy*s, dx*s+dy*c
	}
	nx, ny := dx/e.rx, dy/e.ry
	return nx*nx+ny*ny <= 1.0
}

func insideBloubShape(shape string, x, y float64) bool {
	switch shape {
	case "pebble":
		a := math.Atan2(y, x)
		r := 0.94 * (1 + 0.075*math.Cos(2*a+0.5) + 0.035*math.Cos(3*a+2.1))
		return x*x+y*y <= r*r
	case "squircle":
		return math.Pow(math.Abs(x)/0.95, 4.2)+math.Pow(math.Abs(y)/0.95, 4.2) <= 1.0
	case "square":
		return roundedBoxSDF(x, y, 0.72, 0.72, 0.22) <= 0
	case "capsule":
		return roundedBoxSDF(x, y, 0.72, 0.56, 0.56) <= 0
	case "diamond":
		rx, ry := (x+y)*math.Sqrt2/2, (y-x)*math.Sqrt2/2
		return roundedBoxSDF(rx, ry, 0.54, 0.54, 0.22) <= 0
	case "triangle":
		return regularPolygonSDF(x, y-0.08, 3, 0.78, -math.Pi/2, 0.24) <= 0
	case "pentagon":
		return regularPolygonSDF(x, y-0.02, 5, 0.78, -math.Pi/2, 0.20) <= 0
	case "hexagon":
		return regularPolygonSDF(x, y, 6, 0.80, 0, 0.18) <= 0
	case "cloud":
		return circleHit(x+0.42, y-0.18, 0.50) ||
			circleHit(x-0.44, y-0.18, 0.46) ||
			circleHit(x-0.02, y-0.28, 0.56) ||
			circleHit(x+0.22, y+0.28, 0.45) ||
			circleHit(x-0.28, y+0.22, 0.42)
	case "droplet":
		if circleHit(x, y-0.24, 0.64) {
			return true
		}
		if y >= -0.92 && y <= 0.24 {
			t := (y + 0.92) / 1.16
			halfW := 0.05 + 0.59*math.Pow(t, 0.85)
			return math.Abs(x) <= halfW
		}
		return false
	case "ghost":
		if circleHit(x, y+0.12, 0.76) {
			return true
		}
		if math.Abs(x) <= 0.76 && y >= -0.12 && y <= 0.58 {
			return true
		}
		return circleHit(x+0.50, y-0.60, 0.26) || circleHit(x, y-0.62, 0.26) || circleHit(x-0.50, y-0.60, 0.26)
	case "jellyfish":
		if y <= 0.28 && circleHit(x, y-0.14, 0.84) {
			return true
		}
		if math.Abs(x) <= 0.80 && y >= 0 && y <= 0.28 {
			return true
		}
		for i := range 5 {
			tx := -0.60 + float64(i)*0.30
			if circleHit(x-tx, y-0.36, 0.18) {
				return true
			}
		}
		return false
	case "octopus":
		if circleHit(x, y+0.16, 0.74) {
			return true
		}
		if math.Abs(x) <= 0.64 && y >= -0.10 && y <= 0.46 {
			return true
		}
		return circleHit(x+0.68, y-0.50, 0.22) || circleHit(x+0.24, y-0.58, 0.22) ||
			circleHit(x-0.24, y-0.58, 0.22) || circleHit(x-0.68, y-0.50, 0.22)
	default: // circle
		return x*x+y*y <= 0.94*0.94
	}
}

func circleHit(dx, dy, r float64) bool {
	return dx*dx+dy*dy <= r*r
}

func roundedBoxSDF(x, y, bx, by, r float64) float64 {
	qx := math.Abs(x) - (bx - r)
	qy := math.Abs(y) - (by - r)
	ox, oy := math.Max(qx, 0), math.Max(qy, 0)
	return math.Hypot(ox, oy) + math.Min(math.Max(qx, qy), 0) - r
}

func regularPolygonSDF(x, y float64, n int, radius, rot, corner float64) float64 {
	// Distance to a convex regular polygon with rounded corners via half-plane intersection.
	apothem := radius*math.Cos(math.Pi/float64(n)) - corner
	maxD := -math.MaxFloat64
	for i := range n {
		theta := rot + (float64(i)+0.5)*2*math.Pi/float64(n)
		d := x*math.Cos(theta) + y*math.Sin(theta) - apothem
		if d > maxD {
			maxD = d
		}
	}
	if maxD <= 0 {
		return maxD - corner
	}
	// Smooth corner rounding outside the inner apothem.
	var sx, sy float64
	for i := range n {
		theta := rot + (float64(i)+0.5)*2*math.Pi/float64(n)
		d := x*math.Cos(theta) + y*math.Sin(theta) - apothem
		if d > 0 {
			sx += d * math.Cos(theta)
			sy += d * math.Sin(theta)
		}
	}
	return math.Hypot(sx, sy) - corner
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}

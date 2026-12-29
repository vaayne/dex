package bot

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

type bloubEyeSpec struct {
	cx, cy float64 // center in normalized [-1, 1] body coordinates
	rx, ry float64 // radii in normalized body coordinates
}

// Bloub light palette for static native images.
var bloubPaletteRGB = map[string]color.NRGBA{
	"ink":       {R: 0x00, G: 0x00, B: 0x00, A: 0xff},
	"brown":     {R: 0xa1, G: 0x6c, B: 0x39, A: 0xff},
	"red":       {R: 0xfb, G: 0x2c, B: 0x3f, A: 0xff},
	"orange":    {R: 0xfe, G: 0x6a, B: 0x10, A: 0xff},
	"amber":     {R: 0xf6, G: 0x93, B: 0x12, A: 0xff},
	"green":     {R: 0x13, G: 0xc1, B: 0x6f, A: 0xff},
	"turquoise": {R: 0x15, G: 0xb8, B: 0xa3, A: 0xff},
	"blue":      {R: 0x1e, G: 0x86, B: 0xfc, A: 0xff},
	"purple":    {R: 0x90, G: 0x5a, B: 0xfa, A: 0xff},
	"pink":      {R: 0xf9, G: 0x34, B: 0x98, A: 0xff},
	"gray":      {R: 0x95, G: 0x95, B: 0x95, A: 0xff},
}

var defaultBloubEyes = [2]bloubEyeSpec{
	{cx: -0.24, cy: -0.04, rx: 0.12, ry: 0.19},
	{cx: 0.24, cy: -0.04, rx: 0.12, ry: 0.19},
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
	eyeColor := color.NRGBA{R: 0xf9, G: 0xf9, B: 0xf9, A: 0xff}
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
	case "spark":
		return math.Hypot(x, y) <= 0.79+0.17*math.Cos(4*math.Atan2(y, x))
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
	case "flower":
		return math.Hypot(x, y) <= 0.8-0.16*math.Sin(5*math.Atan2(y, x))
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

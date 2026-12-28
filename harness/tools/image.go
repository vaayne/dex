package tools

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"image"
	_ "image/gif" // Register GIF for image.Decode.
	"image/jpeg"
	"image/png"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // Register WebP for image.Decode.

	"github.com/vaayne/dex/harness/durable"
)

const imageEdge = 2000
const imageBytes = 4.5 * 1024 * 1024 // Base64 bytes on the model request.

func prepareImage(data []byte, mime string) (durable.ToolExecutionResult, error) {
	var empty durable.ToolExecutionResult
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return empty, fmt.Errorf("image header: %w", err)
	}
	// Bound decoded memory independently of the compressed input size.
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 16384 || cfg.Height > 16384 || cfg.Width*cfg.Height > 24_000_000 {
		return empty, fmt.Errorf("image dimensions exceed 16384 per side or 24 megapixels")
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return empty, fmt.Errorf("decode image: %w", err)
	}
	orientation := 1
	if mime == "image/jpeg" {
		orientation = jpegOrientation(data)
	}
	edge := max(cfg.Width, cfg.Height)
	if edge <= imageEdge && base64.StdEncoding.EncodedLen(len(data)) <= imageBytes && orientation == 1 {
		return imageReadResult(data, mime, mime, cfg, orientation, image.Pt(cfg.Width, cfg.Height)), nil
	}
	if mime == "image/gif" || mime == "image/png" && bytes.Contains(data, []byte("acTL")) {
		return empty, fmt.Errorf("cannot resize GIF or animated PNG without losing frames")
	}
	source := mime
	for size := min(edge, imageEdge); size > 0; size = size * 3 / 4 {
		w, h := max(1, (cfg.Width*size+edge/2)/edge), max(1, (cfg.Height*size+edge/2)/edge)
		scaled := image.NewNRGBA(image.Rect(0, 0, w, h))
		draw.ApproxBiLinear.Scale(scaled, scaled.Bounds(), src, src.Bounds(), draw.Src, nil)
		scaled = orient(scaled, orientation)
		var buf bytes.Buffer
		if mime == "image/jpeg" {
			err = jpeg.Encode(&buf, scaled, &jpeg.Options{Quality: 88})
		} else {
			mime = "image/png"
			err = png.Encode(&buf, scaled)
		}
		if err != nil {
			return empty, err
		}
		if base64.StdEncoding.EncodedLen(buf.Len()) <= imageBytes {
			return imageReadResult(buf.Bytes(), source, mime, cfg, orientation, scaled.Bounds().Size()), nil
		}
	}
	return empty, fmt.Errorf("cannot fit image within the model limit")
}

// Report coordinates in the same orientation as the pixels sent to the model.
func imageReadResult(data []byte, source, mime string, cfg image.Config, orientation int, size image.Point) durable.ToolExecutionResult {
	result := imageResult(data, mime)
	note := fmt.Sprintf("Read image file [%s].", mime)
	if source != mime {
		note += fmt.Sprintf(" Converted from %s to %s.", source, mime)
	}
	from := image.Pt(cfg.Width, cfg.Height)
	target := "the original"
	if orientation != 1 {
		if orientation >= 5 {
			from.X, from.Y = from.Y, from.X
		}
		note += fmt.Sprintf(" Applied EXIF orientation %d to the stored %dx%d image.", orientation, cfg.Width, cfg.Height)
		target = "the full-size image after EXIF orientation"
	}
	if from != size {
		note += fmt.Sprintf(" Resized from %dx%d to %dx%d.", from.X, from.Y, size.X, size.Y)
		if from.X*size.Y == from.Y*size.X {
			note += fmt.Sprintf(" Multiply coordinates by %.2f to map them to %s.", float64(from.X)/float64(size.X), target)
		} else {
			note += fmt.Sprintf(" Multiply x by %d/%d and y by %d/%d to map coordinates to %s.", from.X, size.X, from.Y, size.Y, target)
		}
	}
	result.Diagnostics = []durable.ToolDiagnostic{{Severity: durable.DiagnosticInfo, Code: "image", Message: note}}
	return result
}

// Read only the orientation SHORT in the first EXIF directory. Never follow nested offsets.
func jpegOrientation(data []byte) int {
	for data = data[2:]; len(data) >= 4 && data[0] == 0xff; {
		marker := data[1]
		if marker == 0xda || marker == 0xd9 {
			break
		}
		n := int(binary.BigEndian.Uint16(data[2:]))
		if n < 2 || n+2 > len(data) {
			break
		}
		part := data[4 : n+2]
		data = data[n+2:]
		if marker != 0xe1 || len(part) < 14 || !bytes.HasPrefix(part, []byte("Exif\x00\x00")) {
			continue
		}
		tiff := part[6:]
		var order binary.ByteOrder = binary.BigEndian
		if string(tiff[:2]) == "II" {
			order = binary.LittleEndian
		} else if string(tiff[:2]) != "MM" {
			break
		}
		if order.Uint16(tiff[2:]) != 42 {
			break
		}
		offset := order.Uint32(tiff[4:])
		if int64(offset) > int64(len(tiff)-2) {
			break
		}
		dir := tiff[offset:]
		count := order.Uint16(dir)
		dir = dir[2:]
		for range count {
			if len(dir) < 12 {
				break
			}
			if order.Uint16(dir) == 0x112 && order.Uint16(dir[2:]) == 3 && order.Uint32(dir[4:]) == 1 {
				value := order.Uint16(dir[8:])
				if value >= 1 && value <= 8 {
					return int(value)
				}
			}
			dir = dir[12:]
		}
	}
	return 1
}

func orient(src *image.NRGBA, o int) *image.NRGBA {
	if o == 1 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if o >= 5 {
		w, h = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			u, v := x, y
			if o == 2 || o == 3 || o == 6 || o == 7 {
				u = w - 1 - x
			}
			if o == 3 || o == 4 || o == 7 || o == 8 {
				v = h - 1 - y
			}
			if o >= 5 {
				u, v = v, u
			}
			dst.SetNRGBA(x, y, src.NRGBAAt(u, v))
		}
	}
	return dst
}

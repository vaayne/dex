package tools

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"testing"

	"github.com/vaayne/dex/harness/ai"
)

func TestUserReadImageLimits(t *testing.T) {
	t.Parallel()
	// Given a small PNG and a photo with a camera orientation tag.
	var pngBytes, photo bytes.Buffer
	pic := image.NewNRGBA(image.Rect(0, 0, 80, 40))
	for y := range 40 {
		for x := range 40 {
			pic.SetNRGBA(x, y, color.NRGBA{R: 255, A: 255})
		}
	}
	if err := png.Encode(&pngBytes, pic); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&photo, pic, nil); err != nil {
		t.Fatal(err)
	}
	read := func(data []byte, mime string) []byte {
		t.Helper()
		result, err := prepareImage(data, mime)
		if err != nil {
			t.Fatal(err)
		}
		block, ok := result.Output[0].(ai.ImageContent)
		if !ok || len(block.Data) > imageBytes {
			t.Fatal("invalid output")
		}
		decoded, err := base64.StdEncoding.DecodeString(block.Data)
		if err != nil {
			t.Fatal(err)
		}
		return decoded
	}
	// When no transformation is necessary, retain every source byte.
	if !bytes.Equal(read(pngBytes.Bytes(), "image/png"), pngBytes.Bytes()) {
		t.Fatal("small image changed")
	}
	exif := []byte("\xff\xe1\x00\x22Exif\x00\x00II\x2a\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00")
	rotated := append([]byte{0xff, 0xd8}, exif...)
	rotated = append(rotated, photo.Bytes()[2:]...)
	got, err := jpeg.Decode(bytes.NewReader(read(rotated, "image/jpeg")))
	if err != nil || got.Bounds() != image.Rect(0, 0, 40, 80) {
		t.Fatalf("rotation failed: %v", err)
	}
	top, _, _, _ := got.At(15, 10).RGBA()
	bottom, _, _, _ := got.At(15, 60).RGBA()
	if top <= bottom {
		t.Fatal("rotation reversed")
	}
	// Then reject corrupt or oversized headers before decoding the full raster.
	huge := bytes.Clone(pngBytes.Bytes())
	binary.BigEndian.PutUint32(huge[16:], 100000)
	binary.BigEndian.PutUint32(huge[29:], crc32.ChecksumIEEE(huge[12:29]))
	for _, raw := range [][]byte{huge, pngBytes.Bytes()[:35]} {
		if _, err := prepareImage(raw, "image/png"); err == nil {
			t.Fatal("accepted invalid image")
		}
	}
}

func TestUserReadImageFitsEncodedBudget(t *testing.T) {
	t.Parallel()
	// Given a PNG inside the dimension bound with incompressible pixels.
	pic := image.NewNRGBA(image.Rect(0, 0, 1000, 1000))
	rng := rand.New(rand.NewPCG(123, 456))
	for i := range pic.Pix {
		pic.Pix[i] = byte(rng.Uint32())
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, pic); err != nil {
		t.Fatal(err)
	}
	if base64.StdEncoding.EncodedLen(buf.Len()) <= imageBytes {
		t.Fatal("fixture too small")
	}
	// When a model requests the file, the encoded output fits the wire limit.
	result, err := prepareImage(buf.Bytes(), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	block, ok := result.Output[0].(ai.ImageContent)
	if !ok || len(block.Data) == 0 || len(block.Data) > imageBytes {
		t.Fatal("image outside byte budget")
	}
}

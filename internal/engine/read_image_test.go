package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/harness/ai"
)

func TestUserModelReceivesScaledReadImage(t *testing.T) {
	t.Parallel()
	t.Run("png", func(t *testing.T) { checkReadImage(t, false) })
	t.Run("exif6", func(t *testing.T) { checkReadImage(t, true) })
}

func checkReadImage(t *testing.T, rotated bool) {
	// Given an oversized image in the local workspace.
	cfg := Config{DataDir: t.TempDir(), Home: t.TempDir()}
	a := coreEngine(t, cfg)
	ref := coreCreate(t, a, "alpha", coreOptions("tool"))
	var raw bytes.Buffer
	pic := image.NewRGBA(image.Rect(0, 0, 4000, 800))
	name := "wide.png"
	width, height := 2000, 400
	want := "Resized from 4000x800 to 2000x400. Multiply coordinates by 2.00 to map them to the original."
	if rotated {
		name = "wide.jpg"
		width, height = 400, 2000
		want = "Applied EXIF orientation 6 to the stored 4000x800 image. Resized from 800x4000 to 400x2000. Multiply coordinates by 2.00 to map them to the full-size image after EXIF orientation."
		if err := jpeg.Encode(&raw, pic, nil); err != nil {
			t.Fatal(err)
		}
		exif := []byte("\xff\xe1\x00\x22Exif\x00\x00II\x2a\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00")
		data := raw.Bytes()
		raw = bytes.Buffer{}
		raw.Write(data[:2])
		raw.Write(exif)
		raw.Write(data[2:])
	} else if err := png.Encode(&raw, pic); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfg.DataDir, "agents", "alpha", "workspace"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.DataDir, "agents", "alpha", "workspace", name), raw.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	observed := make(chan ai.ToolResultMessage, 1)
	p := *a.Catalog.Models.GetProvider("faux")
	stream := p.StreamSimple
	p.StreamSimple = func(ctx context.Context, m *ai.Model, tc ai.TranscriptContext, o ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		for _, msg := range tc.Messages() {
			if tr, ok := msg.(ai.ToolResultMessage); ok && tr.ToolName == "read" {
				select {
				case observed <- tr:
				default:
				}
			}
		}
		return stream(ctx, m, tc, o)
	}
	a.Catalog.Models.SetProvider(&p)
	// When read sends its result to the next model request.
	outcome := coreWait(t, coreSubmit(t, a, ref, "image", `read {"path":"`+name+`"}`, "tool"))
	// Then the provider sees a decodable, proportional image inside both limits.
	select {
	case tr := <-observed:
		if len(tr.Content) == 0 {
			t.Fatal("empty result")
		}
		img, ok := tr.Content[0].(ai.ImageContent)
		if !ok || !strings.Contains(ai.ContentText(tr.Content), want) {
			t.Fatalf("missing image or coordinate note: %.300q", ai.ContentText(tr.Content))
		}
		data, err := base64.StdEncoding.DecodeString(img.Data)
		if err != nil {
			t.Fatal(err)
		}
		config, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || config.Width != width || config.Height != height || img.MimeType != "image/"+format || len(img.Data) > 4.5*1024*1024 {
			t.Fatalf("model received %dx%d %s, err=%v", config.Width, config.Height, img.MimeType, err)
		}
	default:
		t.Fatalf("model did not receive the image: %+v", outcome)
	}
}

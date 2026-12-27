package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/harness/ai"
)

func TestUserModelReceivesScaledReadImage(t *testing.T) {
	t.Parallel()
	// Given an oversized PNG in the local workspace.
	cfg := Config{DataDir: t.TempDir(), Home: t.TempDir()}
	a := coreEngine(t, cfg)
	ref := coreCreate(t, a, "alpha", coreOptions("tool"))
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 4000, 800))); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfg.DataDir, "agents", "alpha", "workspace"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.DataDir, "agents", "alpha", "workspace", "wide.png"), raw.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	observed := make(chan ai.ImageContent, 1)
	p := *a.Catalog.Models.GetProvider("faux")
	stream := p.StreamSimple
	p.StreamSimple = func(ctx context.Context, m *ai.Model, tc ai.TranscriptContext, o ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		for _, msg := range tc.Messages() {
			if tr, ok := msg.(ai.ToolResultMessage); ok && tr.ToolName == "read" {
				for _, part := range tr.Content {
					if img, ok := part.(ai.ImageContent); ok {
						select {
						case observed <- img:
						default:
						}
					}
				}
			}
		}
		return stream(ctx, m, tc, o)
	}
	a.Catalog.Models.SetProvider(&p)
	// When read sends its result to the next model request.
	outcome := coreWait(t, coreSubmit(t, a, ref, "image", `read {"path":"wide.png"}`, "tool"))
	// Then the provider sees a decodable, proportional image inside both limits.
	select {
	case img := <-observed:
		data, err := base64.StdEncoding.DecodeString(img.Data)
		if err != nil {
			t.Fatal(err)
		}
		config, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || config.Width != 2000 || config.Height != 400 || img.MimeType != "image/"+format || len(img.Data) > 4.5*1024*1024 {
			t.Fatalf("model received %dx%d %s, err=%v", config.Width, config.Height, img.MimeType, err)
		}
	default:
		t.Fatalf("model did not receive the image: %+v", outcome)
	}
}

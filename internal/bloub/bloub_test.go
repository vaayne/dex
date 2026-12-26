package bloub_test

import (
	"bytes"
	"errors"
	"image/png"
	"testing"

	"github.com/vaayne/dex/internal/bloub"
)

func TestParseNormalizeAndResolve(t *testing.T) {
	t.Parallel()

	if got := bloub.Resolve("default", "Dex", ""); got.Canonical != bloub.DefaultBotBloubAvatar {
		t.Fatalf("default bot avatar = %q, want %q", got.Canonical, bloub.DefaultBotBloubAvatar)
	}
	if got, ok := bloub.Normalize("bloub:plush:vita"); !ok || got != "bloub:plush:vita" {
		t.Fatalf("Normalize(bloub:plush:vita) = %q, %t", got, ok)
	}
	if _, ok := bloub.Normalize("upload"); ok {
		t.Fatal("Normalize(upload) should be false")
	}
	if _, ok := bloub.Normalize("bloub:plush:unknown"); ok {
		t.Fatal("Normalize(bloub:plush:unknown) should be false")
	}
	for legacy, want := range bloub.LegacyMascotBloub {
		gotNorm, ok := bloub.Normalize("mascot:" + legacy)
		if !ok || gotNorm != want {
			t.Fatalf("Normalize(mascot:%s) = %q (%t), want %q", legacy, gotNorm, ok, want)
		}
		gotRes := bloub.Resolve("any", "Any", "mascot:"+legacy)
		if gotRes.Canonical != want {
			t.Fatalf("Resolve(mascot:%s) = %q, want %q", legacy, gotRes.Canonical, want)
		}
	}
	// Deterministic fallback hash for non-default bots.
	a := bloub.Resolve("bot-alpha", "Alpha", "")
	b := bloub.Resolve("bot-alpha", "Alpha", "")
	if a != b || a.Canonical == "" {
		t.Fatalf("non-deterministic fallback: %+v vs %+v", a, b)
	}
}

func TestRenderPNGAllCharactersAndShapes(t *testing.T) {
	t.Parallel()

	for _, ch := range bloub.BloubCharacters {
		spec, ok := bloub.Parse("bloub:plush:" + ch)
		if !ok {
			t.Fatalf("Parse character %q failed", ch)
		}
		raw, err := bloub.RenderPNG(spec, 34)
		if err != nil {
			t.Fatalf("RenderPNG(%q): %v", spec.Canonical, err)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil || cfg.Width != 34 || cfg.Height != 34 {
			t.Fatalf("RenderPNG(%q) = %dx%d err=%v", spec.Canonical, cfg.Width, cfg.Height, err)
		}
	}
	for _, shape := range bloub.BloubShapes {
		spec, ok := bloub.Parse("bloub:flat:" + shape + ":cream")
		if !ok {
			t.Fatalf("Parse shape %q failed", shape)
		}
		raw, err := bloub.RenderPNG(spec, 20)
		if err != nil {
			t.Fatalf("RenderPNG(%q): %v", spec.Canonical, err)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil || cfg.Width != 20 || cfg.Height != 20 {
			t.Fatalf("RenderPNG(%q) = %dx%d err=%v", spec.Canonical, cfg.Width, cfg.Height, err)
		}
	}
}

func TestAvatarImageTypeValidation(t *testing.T) {
	t.Parallel()
	pngImg, err := bloub.RenderPNG(bloub.Resolve("default", "Dex", ""), 20)
	if err != nil {
		t.Fatal(err)
	}
	if kind, err := bloub.AvatarImageType(pngImg); err != nil || kind != "image/png" {
		t.Fatalf("png = %q, %v", kind, err)
	}
	if _, err := bloub.AvatarImageType(nil); !errors.Is(err, bloub.ErrInvalidAvatar) {
		t.Fatalf("empty = %v", err)
	}
	if _, err := bloub.AvatarImageType([]byte("plain text")); !errors.Is(err, bloub.ErrInvalidAvatar) {
		t.Fatalf("text = %v", err)
	}
	big := make([]byte, bloub.AvatarMaxSize+1)
	if _, err := bloub.AvatarImageType(big); !errors.Is(err, bloub.ErrAvatarTooLarge) {
		t.Fatalf("oversized = %v", err)
	}
}

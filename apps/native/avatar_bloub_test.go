package main

import (
	"bytes"
	"image/png"
	"testing"
)

func TestBloubPNG2xCachingAndDeterminism(t *testing.T) {
	t.Parallel()

	first := bloubPNG("default", "Dex", "", 32)
	if len(first) == 0 {
		t.Fatal("expected non-empty PNG for default bot")
	}
	img, err := png.Decode(bytes.NewReader(first))
	if err != nil {
		t.Fatalf("invalid PNG: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 64 || b.Dy() != 64 {
		t.Fatalf("expected 2x Retina 64x64 PNG, got %dx%d", b.Dx(), b.Dy())
	}

	second := bloubPNG("default", "Dex", "", 32)
	if !bytes.Equal(first, second) {
		t.Fatal("expected cached Bloub PNG to match deterministically")
	}

	other := bloubPNG("coder", "Coder", "bloub:flat:ghost:purple", 20)
	img2, err := png.Decode(bytes.NewReader(other))
	if err != nil {
		t.Fatalf("invalid explicit Bloub PNG: %v", err)
	}
	if b := img2.Bounds(); b.Dx() != 40 || b.Dy() != 40 {
		t.Fatalf("expected 2x Retina 40x40 PNG, got %dx%d", b.Dx(), b.Dy())
	}
	if bytes.Equal(first, other) {
		t.Fatal("distinct bot specs should not produce identical PNGs")
	}
}

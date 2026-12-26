//go:build !js

package main

import (
	"bytes"
	"fmt"
	"image"
	_ "image/jpeg" // Register JPEG decoding.
	"image/png"
	"sync"

	"github.com/vaayne/dex/internal/bot"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // Register WebP decoding.
)

const (
	// The Live Activity image scale is 1, so match the slot in pixels.
	activityAvatarLarge     = 34
	activityAvatarSmall     = 20
	activityAvatarMaxPixels = 16 << 20
)

type activityAvatarImages struct {
	large, small []byte
}

var (
	bloubActivityAvatarMu    sync.RWMutex
	bloubActivityAvatarCache = map[string]activityAvatarImages{}
)

func builtinBloubActivityAvatars(spec bot.BloubAvatar) activityAvatarImages {
	bloubActivityAvatarMu.RLock()
	if cached, ok := bloubActivityAvatarCache[spec.Canonical]; ok {
		bloubActivityAvatarMu.RUnlock()
		return cached
	}
	bloubActivityAvatarMu.RUnlock()

	large, err := bot.RenderBloubPNG(spec, activityAvatarLarge)
	if err != nil {
		return activityAvatarImages{}
	}
	small, err := bot.RenderBloubPNG(spec, activityAvatarSmall)
	if err != nil {
		return activityAvatarImages{}
	}
	images := activityAvatarImages{large: large, small: small}
	bloubActivityAvatarMu.Lock()
	if existing, ok := bloubActivityAvatarCache[spec.Canonical]; ok {
		bloubActivityAvatarMu.Unlock()
		return existing
	}
	bloubActivityAvatarCache[spec.Canonical] = images
	bloubActivityAvatarMu.Unlock()
	return images
}

func activityAvatar(in mainActivityInput) activityAvatarImages {
	if in.Avatar == bot.AvatarUpload && len(in.AvatarImage.large) > 0 {
		return in.AvatarImage.activityAvatarImages
	}
	spec := bot.ResolveBloubAvatar(in.BotID, in.BotName, in.Avatar)
	return builtinBloubActivityAvatars(spec)
}

func makeActivityAvatars(data []byte) (activityAvatarImages, error) {
	reader := bytes.NewReader(data)
	cfg, _, err := image.DecodeConfig(reader)
	if err != nil {
		return activityAvatarImages{}, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > activityAvatarMaxPixels/cfg.Height {
		return activityAvatarImages{}, fmt.Errorf("avatar dimensions exceed the pixel budget: %d×%d", cfg.Width, cfg.Height)
	}
	reader.Reset(data)
	source, _, err := image.Decode(reader)
	if err != nil {
		return activityAvatarImages{}, err
	}

	bounds := source.Bounds()
	side := min(bounds.Dx(), bounds.Dy())
	start := bounds.Min.Add(image.Pt((bounds.Dx()-side)/2, (bounds.Dy()-side)/2))
	crop := image.Rectangle{Min: start, Max: start.Add(image.Pt(side, side))}
	thumbnail := func(size int) ([]byte, error) {
		dst := image.NewNRGBA(image.Rect(0, 0, size, size))
		draw.BiLinear.Scale(dst, dst.Bounds(), source, crop, draw.Src, nil)
		var out bytes.Buffer
		err := png.Encode(&out, dst)
		return out.Bytes(), err
	}
	large, err := thumbnail(activityAvatarLarge)
	if err != nil {
		return activityAvatarImages{}, err
	}
	small, err := thumbnail(activityAvatarSmall)
	if err != nil {
		return activityAvatarImages{}, err
	}
	return activityAvatarImages{large: large, small: small}, nil
}

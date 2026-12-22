package main

import (
	"bytes"
	"cmp"
	"fmt"
	"image"
	_ "image/jpeg" // Register JPEG decoding.
	"image/png"
	"slices"
	"strings"
	"sync"

	"github.com/vaayne/dex/apps/assets"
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

var builtinActivityAvatars = func() map[string]func() activityAvatarImages {
	load := func(path string) func() activityAvatarImages {
		return sync.OnceValue(func() activityAvatarImages {
			data, err := assets.BotAvatars.ReadFile(path)
			if err != nil {
				return activityAvatarImages{}
			}
			images, _ := makeActivityAvatars(data)
			return images
		})
	}
	avatars := map[string]func() activityAvatarImages{"default": load("dex-avatar.png")}
	for _, name := range bot.Mascots {
		avatars[name] = load("bots/" + name + ".webp")
	}
	return avatars
}()

func activityAvatar(in mainActivityInput) activityAvatarImages {
	if in.Avatar == bot.AvatarUpload && len(in.AvatarImage.large) > 0 {
		return in.AvatarImage.activityAvatarImages
	}
	mascot, hasMascot := strings.CutPrefix(in.Avatar, "mascot:")
	var name string
	switch {
	case hasMascot && slices.Contains(bot.Mascots, mascot):
		name = mascot
	case in.BotID == "default":
		name = "default"
	default:
		// Match the code-point hash in Web's bot-avatar.tsx.
		hash := 0
		for _, r := range cmp.Or(in.BotID, in.BotName) {
			hash = (hash*31 + int(r)) % len(bot.Mascots)
		}
		name = bot.Mascots[hash]
	}
	return builtinActivityAvatars[name]()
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

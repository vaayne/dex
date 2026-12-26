// Package bloub provides pure-Go Bloub avatar catalogs, resolution, image
// validation, and static PNG rendering with standard-library-only dependencies
// so both native and js/wasm targets can share it.
package bloub

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// Bloub avatar catalogs. Keep every slice and map in sync with
// apps/web/src/components/bot-avatar.tsx so Web and native render the same
// avatar for defaults, explicit choices, and legacy mascot values.
var (
	BloubCharacters = []string{"nexo", "vita", "cloe", "malu", "yoshi", "fred"}
	BloubShapes     = []string{
		"circle", "pebble", "squircle", "capsule", "triangle", "hexagon", "cloud",
		"droplet", "square", "diamond", "pentagon", "ghost", "jellyfish", "octopus",
	}
	BloubColors = []string{
		"ink", "brown", "red", "orange", "amber", "green",
		"turquoise", "blue", "purple", "pink", "gray", "cream",
	}
	DefaultBloubAvatars = []string{
		"bloub:plush:vita",
		"bloub:plush:cloe",
		"bloub:plush:malu",
		"bloub:plush:yoshi",
		"bloub:plush:fred",
		"bloub:plush:nexo",
		"bloub:flat:ghost:purple",
		"bloub:flat:cloud:blue",
		"bloub:flat:octopus:pink",
		"bloub:flat:droplet:turquoise",
		"bloub:flat:squircle:green",
		"bloub:flat:pebble:amber",
		"bloub:plush:ghost:purple",
		"bloub:plush:cloud:blue",
		"bloub:plush:jellyfish:turquoise",
		"bloub:plush:diamond:orange",
		"bloub:flat:hexagon:red",
		"bloub:flat:triangle:ink",
	}
)

// DefaultBotBloubAvatar is the built-in avatar of the default Bot when no
// explicit avatar is stored.
const DefaultBotBloubAvatar = "bloub:plush:nexo"

// AvatarUpload is the stored avatar value of an uploaded image.
const AvatarUpload = "upload"

// AvatarMaxSize is the largest uploaded avatar image, in bytes.
const AvatarMaxSize = 5 << 20

var avatarImageTypes = []string{"image/png", "image/jpeg", "image/webp"}

// ErrAvatarTooLarge means that an uploaded avatar image is larger than AvatarMaxSize.
var ErrAvatarTooLarge = errors.New("avatar image too large")

// ErrInvalidAvatar means that an avatar image is empty or uses an unsupported format.
var ErrInvalidAvatar = errors.New("invalid avatar image")

// LegacyMascotBloub maps retired built-in mascot:<name> values deterministically
// to Bloub presets so existing databases and configs never fail or show broken
// avatars.
var LegacyMascotBloub = map[string]string{
	"cat":        "bloub:plush:nexo",
	"dog":        "bloub:plush:fred",
	"fox":        "bloub:plush:yoshi",
	"bear":       "bloub:plush:pebble:brown",
	"panda":      "bloub:flat:circle:ink",
	"red-panda":  "bloub:plush:squircle:orange",
	"rabbit":     "bloub:plush:cloe",
	"owl":        "bloub:plush:malu",
	"penguin":    "bloub:flat:droplet:blue",
	"frog":       "bloub:plush:vita",
	"koala":      "bloub:plush:circle:gray",
	"capybara":   "bloub:plush:capsule:brown",
	"axolotl":    "bloub:plush:jellyfish:pink",
	"raccoon":    "bloub:flat:pentagon:gray",
	"hamster":    "bloub:plush:pebble:amber",
	"hedgehog":   "bloub:flat:hexagon:brown",
	"octopus":    "bloub:plush:octopus:purple",
	"duck":       "bloub:plush:droplet:amber",
	"robot":      "bloub:flat:square:turquoise",
	"corgi":      "bloub:plush:capsule:orange",
	"polar-bear": "bloub:flat:cloud:cream",
	"dolphin":    "bloub:flat:droplet:turquoise",
	"parrot":     "bloub:flat:triangle:green",
	"cloud":      "bloub:plush:cloud:blue",
}

// Spec is a resolved built-in Bloub avatar specification.
type Spec struct {
	Style     string // "plush" or "flat"
	Character string // non-empty for plush character presets
	Shape     string // non-empty for custom plush or flat avatars
	Color     string // palette name for custom plush or flat avatars
	Canonical string // canonical stored string, e.g. "bloub:plush:nexo"
}

// Parse parses a stored bloub:* avatar string.
func Parse(avatar string) (Spec, bool) {
	rest, ok := strings.CutPrefix(avatar, "bloub:")
	if !ok {
		return Spec{}, false
	}
	parts := strings.Split(rest, ":")
	switch len(parts) {
	case 2:
		if parts[0] == "plush" && slices.Contains(BloubCharacters, parts[1]) {
			return Spec{
				Style:     "plush",
				Character: parts[1],
				Canonical: "bloub:plush:" + parts[1],
			}, true
		}
	case 3:
		if (parts[0] == "plush" || parts[0] == "flat") &&
			slices.Contains(BloubShapes, parts[1]) &&
			slices.Contains(BloubColors, parts[2]) {
			return Spec{
				Style:     parts[0],
				Shape:     parts[1],
				Color:     parts[2],
				Canonical: "bloub:" + parts[0] + ":" + parts[1] + ":" + parts[2],
			}, true
		}
	}
	return Spec{}, false
}

// Normalize maps any explicit bloub:* or legacy mascot:* avatar value to its
// canonical bloub:* string. Empty, "upload", and unknown values return false.
func Normalize(avatar string) (string, bool) {
	if spec, ok := Parse(avatar); ok {
		return spec.Canonical, true
	}
	if legacy, ok := strings.CutPrefix(avatar, "mascot:"); ok {
		if mapped, exists := LegacyMascotBloub[legacy]; exists {
			if spec, valid := Parse(mapped); valid {
				return spec.Canonical, true
			}
		}
	}
	return "", false
}

// Resolve maps any Bot identity and stored avatar string (including empty
// values, legacy mascot:* values, or unknown fallback strings) to a
// deterministic Spec.
func Resolve(id, name, avatar string) Spec {
	if canonical, ok := Normalize(avatar); ok {
		spec, _ := Parse(canonical)
		return spec
	}
	if id == "default" {
		spec, _ := Parse(DefaultBotBloubAvatar)
		return spec
	}
	// Match the code-point hash in Web's bot-avatar.tsx.
	hash := 0
	for _, r := range cmp.Or(id, name) {
		hash = (hash*31 + int(r)) % len(DefaultBloubAvatars)
	}
	spec, _ := Parse(DefaultBloubAvatars[hash])
	return spec
}

// AvatarImageType returns the sniffed type of an uploaded avatar, or an error
// when the bytes are not a PNG, JPEG, or WebP image.
func AvatarImageType(data []byte) (string, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("%w: avatar image is empty", ErrInvalidAvatar)
	}
	if len(data) > AvatarMaxSize {
		return "", fmt.Errorf("%w: %w: avatar image is larger than %d bytes", ErrAvatarTooLarge, ErrInvalidAvatar, AvatarMaxSize)
	}
	kind := http.DetectContentType(data)
	if !slices.Contains(avatarImageTypes, kind) {
		return "", fmt.Errorf("%w: avatar image must be PNG, JPEG, or WebP", ErrInvalidAvatar)
	}
	return kind, nil
}

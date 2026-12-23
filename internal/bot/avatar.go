package bot

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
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

// BloubAvatar is a resolved built-in Bloub avatar specification.
type BloubAvatar struct {
	Style     string // "plush" or "flat"
	Character string // non-empty for plush character presets
	Shape     string // non-empty for custom plush or flat avatars
	Color     string // palette name for custom plush or flat avatars
	Canonical string // canonical stored string, e.g. "bloub:plush:nexo"
}

// ParseBloubAvatar parses a stored bloub:* avatar string.
func ParseBloubAvatar(avatar string) (BloubAvatar, bool) {
	rest, ok := strings.CutPrefix(avatar, "bloub:")
	if !ok {
		return BloubAvatar{}, false
	}
	parts := strings.Split(rest, ":")
	switch len(parts) {
	case 2:
		if parts[0] == "plush" && slices.Contains(BloubCharacters, parts[1]) {
			return BloubAvatar{
				Style:     "plush",
				Character: parts[1],
				Canonical: "bloub:plush:" + parts[1],
			}, true
		}
	case 3:
		if (parts[0] == "plush" || parts[0] == "flat") &&
			slices.Contains(BloubShapes, parts[1]) &&
			slices.Contains(BloubColors, parts[2]) {
			return BloubAvatar{
				Style:     parts[0],
				Shape:     parts[1],
				Color:     parts[2],
				Canonical: "bloub:" + parts[0] + ":" + parts[1] + ":" + parts[2],
			}, true
		}
	}
	return BloubAvatar{}, false
}

// ResolveBloubAvatar maps any Bot identity and stored avatar string (including
// empty values, legacy mascot:* values, or unknown fallback strings) to a
// deterministic BloubAvatar.
func ResolveBloubAvatar(id, name, avatar string) BloubAvatar {
	if spec, ok := ParseBloubAvatar(avatar); ok {
		return spec
	}
	if legacy, ok := strings.CutPrefix(avatar, "mascot:"); ok {
		if mapped, exists := LegacyMascotBloub[legacy]; exists {
			if spec, valid := ParseBloubAvatar(mapped); valid {
				return spec
			}
		}
	}
	if id == "default" {
		spec, _ := ParseBloubAvatar(DefaultBotBloubAvatar)
		return spec
	}
	// Match the code-point hash in Web's bot-avatar.tsx.
	hash := 0
	for _, r := range cmp.Or(id, name) {
		hash = (hash*31 + int(r)) % len(DefaultBloubAvatars)
	}
	spec, _ := ParseBloubAvatar(DefaultBloubAvatars[hash])
	return spec
}

// AvatarUpload is the stored avatar value of an uploaded image.
// The image itself is in bot_avatars, so listing Bots never loads it.
const AvatarUpload = "upload"

// AvatarMaxSize is the largest uploaded avatar image, in bytes.
const AvatarMaxSize = 5 << 20

var avatarImageTypes = []string{"image/png", "image/jpeg", "image/webp"}

// ErrAvatarTooLarge means that an uploaded avatar image is larger than AvatarMaxSize.
var ErrAvatarTooLarge = errors.New("avatar image too large")

// AvatarImageType returns the sniffed type of an uploaded avatar, or an error when the
// bytes are not a PNG, JPEG, or WebP image.
func AvatarImageType(data []byte) (string, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("%w: avatar image is empty", ErrInvalid)
	}
	if len(data) > AvatarMaxSize {
		return "", fmt.Errorf("%w: %w: avatar image is larger than %d bytes", ErrAvatarTooLarge, ErrInvalid, AvatarMaxSize)
	}
	kind := http.DetectContentType(data)
	if !slices.Contains(avatarImageTypes, kind) {
		return "", fmt.Errorf("%w: avatar image must be PNG, JPEG, or WebP", ErrInvalid)
	}
	return kind, nil
}

// cleanAvatar validates a stored avatar value. savedAvatar is the previously stored
// avatar of an existing Bot (empty when creating a Bot); an unchanged legacy mascot:*
// value is preserved so unrelated settings saves never break existing Bots.
// hasUpload reports whether an uploaded image is stored for the Bot.
func cleanAvatar(avatar, savedAvatar string, hasUpload bool) (string, error) {
	switch {
	case avatar == "":
		return "", nil
	case avatar == AvatarUpload:
		if !hasUpload {
			return "", fmt.Errorf("%w: upload an avatar image before selecting it", ErrInvalid)
		}
		return avatar, nil
	case savedAvatar != "" && avatar == savedAvatar && strings.HasPrefix(avatar, "mascot:"):
		return avatar, nil
	}
	if spec, ok := ParseBloubAvatar(avatar); ok {
		return spec.Canonical, nil
	}
	return "", fmt.Errorf("%w: unknown avatar %q", ErrInvalid, avatar)
}

func (s *Service) hasAvatarImage(ctx context.Context, botID string) (bool, error) {
	_, err := s.q.GetBotAvatarImage(ctx, botID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// SetAvatarImage stores an uploaded avatar image for a Bot and selects it.
func (s *Service) SetAvatarImage(ctx context.Context, botID string, data []byte) error {
	kind, err := AvatarImageType(data)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row, err := s.q.GetBot(ctx, botID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := s.q.SetBotAvatarImage(ctx, sqlc.SetBotAvatarImageParams{BotID: botID, ContentType: kind, Data: data}); err != nil {
		return err
	}
	p := sqlc.UpdateBotSettingsParams{
		Avatar: AvatarUpload,
		Name:   row.Name, ModelProvider: row.ModelProvider, ModelID: row.ModelID, ThinkingLevel: row.ThinkingLevel,
		FallbackProvider: row.FallbackProvider, FallbackModelID: row.FallbackModelID,
		Instructions: row.Instructions, MainInstructions: row.MainInstructions, WorkInstructions: row.WorkInstructions,
		ContextWindow: row.ContextWindow, RunnerID: row.RunnerID, Cwd: row.Cwd, ID: botID,
	}
	if err := s.saveSettings(ctx, row, p); err != nil {
		return err
	}
	s.Changes.Publish(change.TopicBots)
	return nil
}

// AvatarImage returns the uploaded avatar image of a Bot and its content type.
func (s *Service) AvatarImage(ctx context.Context, botID string) ([]byte, string, error) {
	row, err := s.q.GetBotAvatarImage(ctx, botID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	return row.Data, row.ContentType, nil
}

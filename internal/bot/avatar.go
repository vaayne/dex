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
// avatar for defaults, explicit choices, and unknown values.
var (
	BloubShapes = []string{
		"circle", "pebble", "squircle", "capsule", "triangle", "hexagon", "cloud",
		"droplet", "spark", "diamond", "pentagon", "ghost", "flower", "octopus",
	}
	BloubColors = []string{
		"ink", "brown", "red", "orange", "amber", "green",
		"turquoise", "blue", "purple", "pink", "gray",
	}
	DefaultBloubAvatars = []string{
		"bloub:plush:flower:green",
		"bloub:plush:triangle:pink",
		"bloub:plush:circle:purple",
		"bloub:plush:spark:red",
		"bloub:plush:hexagon:amber",
		"bloub:plush:squircle:orange",
		"bloub:flat:ghost:purple",
		"bloub:flat:cloud:blue",
		"bloub:flat:octopus:pink",
		"bloub:flat:droplet:turquoise",
		"bloub:flat:squircle:green",
		"bloub:flat:pebble:amber",
		"bloub:plush:ghost:purple",
		"bloub:plush:cloud:blue",
		"bloub:plush:octopus:turquoise",
		"bloub:plush:diamond:orange",
		"bloub:flat:hexagon:red",
		"bloub:flat:triangle:ink",
	}
)

// DefaultBotBloubAvatar is the built-in avatar of the default Bot when no
// explicit avatar is stored.
const DefaultBotBloubAvatar = "bloub:plush:squircle:orange"

// BloubAvatar is a resolved built-in Bloub avatar specification.
type BloubAvatar struct {
	Style     string // "plush" or "flat"
	Shape     string // body shape
	Color     string // palette name for custom plush or flat avatars
	Canonical string // canonical stored string, e.g. "bloub:plush:squircle:orange"
}

// ParseBloubAvatar parses a stored bloub:* avatar string.
func ParseBloubAvatar(avatar string) (BloubAvatar, bool) {
	rest, ok := strings.CutPrefix(avatar, "bloub:")
	if !ok {
		return BloubAvatar{}, false
	}
	parts := strings.Split(rest, ":")
	if len(parts) == 3 &&
		(parts[0] == "plush" || parts[0] == "flat") &&
		slices.Contains(BloubShapes, parts[1]) &&
		slices.Contains(BloubColors, parts[2]) {
		return BloubAvatar{
			Style:     parts[0],
			Shape:     parts[1],
			Color:     parts[2],
			Canonical: avatar,
		}, true
	}
	return BloubAvatar{}, false
}

// ResolveBloubAvatar maps any Bot identity and stored avatar string (including
// empty or unknown values) to a
// deterministic BloubAvatar.
func ResolveBloubAvatar(id, name, avatar string) BloubAvatar {
	if spec, ok := ParseBloubAvatar(avatar); ok {
		return spec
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

// CleanAvatar validates a stored avatar value. savedAvatar is the previously stored
// avatar of an existing Bot (empty when creating a Bot); an unchanged stored
// value is preserved so unrelated settings saves never break existing Bots.
// hasUpload reports whether an uploaded image is stored for the Bot.
func CleanAvatar(avatar, savedAvatar string, hasUpload bool) (string, error) {
	switch avatar {
	case "":
		return "", nil
	case AvatarUpload:
		if !hasUpload {
			return "", fmt.Errorf("%w: upload an avatar image before selecting it", ErrInvalid)
		}
		return avatar, nil
	case savedAvatar:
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

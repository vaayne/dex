package bot

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/vaayne/dex/internal/bloub"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
)

// Bloub avatar catalogs re-exported from internal/bloub for backward compatibility.
var (
	BloubCharacters     = bloub.BloubCharacters
	BloubShapes         = bloub.BloubShapes
	BloubColors         = bloub.BloubColors
	DefaultBloubAvatars = bloub.DefaultBloubAvatars
	LegacyMascotBloub   = bloub.LegacyMascotBloub
)

// DefaultBotBloubAvatar is the built-in avatar of the default Bot when no
// explicit avatar is stored.
const DefaultBotBloubAvatar = bloub.DefaultBotBloubAvatar

// BloubAvatar is a resolved built-in Bloub avatar specification.
type BloubAvatar = bloub.Spec

// ParseBloubAvatar parses a stored bloub:* avatar string.
func ParseBloubAvatar(avatar string) (BloubAvatar, bool) {
	return bloub.Parse(avatar)
}

// ResolveBloubAvatar maps any Bot identity and stored avatar string (including
// empty values, legacy mascot:* values, or unknown fallback strings) to a
// deterministic BloubAvatar.
func ResolveBloubAvatar(id, name, avatar string) BloubAvatar {
	return bloub.Resolve(id, name, avatar)
}

// AvatarUpload is the stored avatar value of an uploaded image.
// The image itself is in bot_avatars, so listing Bots never loads it.
const AvatarUpload = bloub.AvatarUpload

// AvatarMaxSize is the largest uploaded avatar image, in bytes.
const AvatarMaxSize = bloub.AvatarMaxSize

// ErrAvatarTooLarge means that an uploaded avatar image is larger than AvatarMaxSize.
var ErrAvatarTooLarge = bloub.ErrAvatarTooLarge

// AvatarImageType returns the sniffed type of an uploaded avatar, or an error when the
// bytes are not a PNG, JPEG, or WebP image.
func AvatarImageType(data []byte) (string, error) {
	kind, err := bloub.AvatarImageType(data)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalid, err)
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

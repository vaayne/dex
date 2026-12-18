package bot

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db/sqlc"
)

// Mascots are the built-in Bot avatar images, in the order the clients hash Bot IDs with.
// Keep the order in sync with apps/web/src/components/bot-avatar.tsx and apps/web/embed.go:
// an added or moved name changes the default avatar of existing Bots.
var Mascots = []string{
	"cat", "dog", "fox", "bear", "panda", "red-panda", "rabbit", "owl",
	"penguin", "frog", "koala", "capybara", "axolotl", "raccoon", "hamster", "hedgehog",
	"octopus", "duck", "robot", "corgi", "polar-bear", "dolphin", "parrot", "cloud",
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

// cleanAvatar validates a stored avatar value. hasUpload reports whether an uploaded
// image is stored for the Bot, which the upload value needs.
func cleanAvatar(avatar string, hasUpload bool) (string, error) {
	switch {
	case avatar == "":
		return "", nil
	case avatar == AvatarUpload:
		if !hasUpload {
			return "", fmt.Errorf("%w: upload an avatar image before selecting it", ErrInvalid)
		}
		return avatar, nil
	case strings.HasPrefix(avatar, "mascot:"):
		if slices.Contains(Mascots, strings.TrimPrefix(avatar, "mascot:")) {
			return avatar, nil
		}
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

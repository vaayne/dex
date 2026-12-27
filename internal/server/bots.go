package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"io"
	"mime/multipart"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
)

func (h *handler) ListBots(ctx context.Context, _ api.ListBotsRequestObject) (api.ListBotsResponseObject, error) {
	bots, err := h.Bots.ListBots(ctx)
	if err != nil {
		return nil, err
	}
	return api.ListBots200JSONResponse{Bots: bots}, nil
}

func (h *handler) CreateBot(ctx context.Context, req api.CreateBotRequestObject) (api.CreateBotResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	b := req.Body
	var thinking *string
	if b.ThinkingLevel != nil {
		level := string(*b.ThinkingLevel)
		thinking = &level
	}
	created, err := h.Bots.CreateBot(ctx, bot.Patch{
		Name:             &b.Name,
		Avatar:           b.Avatar,
		Provider:         b.Provider,
		ModelID:          b.ModelId,
		ThinkingLevel:    thinking,
		FallbackProvider: b.FallbackProvider,
		FallbackModelID:  b.FallbackModelId,
		Instructions:     b.Instructions, MainInstructions: b.MainInstructions, WorkInstructions: b.WorkInstructions,
	})
	if err != nil {
		return nil, err
	}
	return api.CreateBot201JSONResponse(created), nil
}

func (h *handler) GetBot(ctx context.Context, req api.GetBotRequestObject) (api.GetBotResponseObject, error) {
	bot, err := h.Bots.Bot(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	return api.GetBot200JSONResponse(bot), nil
}

func (h *handler) UpdateBot(ctx context.Context, req api.UpdateBotRequestObject) (api.UpdateBotResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	b := req.Body
	var window *int
	if len(b.ContextWindow) != 0 {
		var err error
		window, err = parseContextWindow(b.ContextWindow)
		if err != nil {
			return nil, err
		}
	}
	options := bot.SaveOptions{SetMainInstructions: b.MainInstructions != nil, SetWorkInstructions: b.WorkInstructions != nil, SetContextWindow: len(b.ContextWindow) != 0, SetAvatar: b.Avatar != nil}
	a := bot.Bot{
		Name: b.Name, Avatar: deref(b.Avatar), Provider: b.Provider, ModelID: b.ModelId,
		FallbackProvider: deref(b.FallbackProvider), FallbackModelID: deref(b.FallbackModelId),
		Instructions: deref(b.Instructions), MainInstructions: deref(b.MainInstructions), WorkInstructions: deref(b.WorkInstructions), ContextWindow: window,
	}
	if b.ThinkingLevel != nil {
		a.ThinkingLevel = string(*b.ThinkingLevel)
	} else {
		options.KeepModelLevel = true
	}
	if len(b.Workdir) != 0 {
		var workdir struct {
			RunnerID *string `json:"runnerId"`
			Path     *string `json:"path"`
		}
		if err := json.Unmarshal(b.Workdir, &workdir); err != nil || workdir.RunnerID == nil || workdir.Path == nil {
			return nil, errInvalid
		}
		a.Workdir = bot.Workdir{RunnerID: *workdir.RunnerID, Path: *workdir.Path}
		options.SetWorkdir = true
	}
	if err := h.Bots.SaveBot(ctx, req.BotId, a, options); err != nil {
		return nil, err
	}
	bot, err := h.Bots.Bot(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	return api.UpdateBot200JSONResponse(bot), nil
}

func (h *handler) GetChannels(ctx context.Context, _ api.GetChannelsRequestObject) (api.GetChannelsResponseObject, error) {
	channels, err := h.Pairing.Channels(ctx, botID(ctx))
	if err != nil {
		return nil, err
	}
	return api.GetChannels200JSONResponse(channels), nil
}

func (h *handler) GetNotificationTargets(ctx context.Context, _ api.GetNotificationTargetsRequestObject) (api.GetNotificationTargetsResponseObject, error) {
	targets, err := h.Pairing.NotificationTargets(ctx, botID(ctx))
	if err != nil {
		return nil, err
	}
	return api.GetNotificationTargets200JSONResponse(targets), nil
}

func (h *handler) SetPrimaryNotificationTarget(ctx context.Context, req api.SetPrimaryNotificationTargetRequestObject) (api.SetPrimaryNotificationTargetResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	if err := h.Pairing.SetPrimaryNotificationTarget(ctx, botID(ctx), req.Body.TargetId); err != nil {
		return nil, err
	}
	return api.SetPrimaryNotificationTarget200JSONResponse(ok), nil
}

// PutBotAvatarImage stores the first part named file as the Bot avatar and selects it.
func (h *handler) PutBotAvatarImage(ctx context.Context, req api.PutBotAvatarImageRequestObject) (api.PutBotAvatarImageResponseObject, error) {
	data, err := readAvatar(req.Body)
	if err != nil {
		return nil, err
	}
	if err := h.Bots.SetAvatarImage(ctx, req.BotId, data); err != nil {
		return nil, err
	}
	saved, err := h.Bots.Bot(ctx, req.BotId)
	return api.PutBotAvatarImage200JSONResponse(saved), err
}

func readAvatar(body *multipart.Reader) ([]byte, error) {
	for {
		part, err := body.NextPart()
		if errors.Is(err, io.EOF) {
			return nil, errors.Join(errInvalid, errors.New("the request has no file"))
		}
		if err != nil {
			return nil, uploadError(err)
		}
		if part.FormName() != "file" {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(part, bot.AvatarMaxSize+1))
		if err != nil {
			return nil, uploadError(err)
		}
		return data, nil
	}
}

func (h *handler) GetBotAvatarImage(ctx context.Context, req api.GetBotAvatarImageRequestObject) (api.GetBotAvatarImageResponseObject, error) {
	data, kind, err := h.Bots.AvatarImage(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	return avatarResponse(data, kind), nil
}

func avatarResponse(data []byte, kind string) api.GetBotAvatarImage200AsteriskResponse {
	sum := sha256.Sum256(data)
	etag := `"` + hex.EncodeToString(sum[:]) + `"`
	cache := "private, no-cache"
	nosniff := "nosniff"
	return api.GetBotAvatarImage200AsteriskResponse{
		Body: bytes.NewReader(data), ContentType: kind, ContentLength: int64(len(data)),
		Headers: api.GetBotAvatarImage200ResponseHeaders{CacheControl: &cache, ETag: &etag, XContentTypeOptions: &nosniff},
	}
}

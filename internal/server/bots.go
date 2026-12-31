package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"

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
		Instructions:     b.Instructions,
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
	options := bot.SaveOptions{SetContextWindow: len(b.ContextWindow) != 0, KeepInstructions: b.Instructions == nil, SetAvatar: b.Avatar != nil}
	a := bot.Bot{
		Name: b.Name, Avatar: deref(b.Avatar), Provider: b.Provider, ModelID: b.ModelId,
		FallbackProvider: deref(b.FallbackProvider), FallbackModelID: deref(b.FallbackModelId),
		Instructions: deref(b.Instructions), ContextWindow: window,
	}
	if b.ThinkingLevel != nil {
		a.ThinkingLevel = string(*b.ThinkingLevel)
	} else {
		options.KeepModelLevel = true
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

func (h *handler) GetChannelSettings(ctx context.Context, req api.GetChannelSettingsRequestObject) (api.GetChannelSettingsResponseObject, error) {
	settings, err := h.Pairing.ChannelSettings(ctx, req.ChannelId)
	if err != nil {
		return nil, err
	}
	return api.GetChannelSettings200JSONResponse(settings), nil
}

func (h *handler) GetChannels(ctx context.Context, req api.GetChannelsRequestObject) (api.GetChannelsResponseObject, error) {
	main, err := h.Sessions.Main(ctx, botID(ctx))
	if err != nil {
		return nil, err
	}
	var setup string
	if req.Params.Platform != nil {
		setup = string(*req.Params.Platform)
	}
	channels, err := h.Pairing.Channels(ctx, main.ID, setup)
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
	for {
		part, err := req.Body.NextPart()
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
		if _, err := bot.AvatarImageType(data); err != nil {
			return nil, err
		}
		if err := h.Bots.SetAvatarImage(ctx, req.BotId, data); err != nil {
			return nil, err
		}
		saved, err := h.Bots.Bot(ctx, req.BotId)
		if err != nil {
			return nil, err
		}
		return api.PutBotAvatarImage200JSONResponse(saved), nil
	}
}

func (h *handler) GetBotAvatarImage(ctx context.Context, req api.GetBotAvatarImageRequestObject) (api.GetBotAvatarImageResponseObject, error) {
	data, kind, err := h.Bots.AvatarImage(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	etag := `"` + hex.EncodeToString(sum[:]) + `"`
	cache := "private, no-cache"
	nosniff := "nosniff"
	return api.GetBotAvatarImage200AsteriskResponse{
		Body: bytes.NewReader(data), ContentType: kind, ContentLength: int64(len(data)),
		Headers: api.GetBotAvatarImage200ResponseHeaders{CacheControl: &cache, ETag: &etag, XContentTypeOptions: &nosniff},
	}, nil
}

func (h *handler) ListChannels(ctx context.Context, _ api.ListChannelsRequestObject) (api.ListChannelsResponseObject, error) {
	rows, err := h.Pairing.List(ctx)
	if err != nil {
		return nil, err
	}
	list := make(api.ListChannels200JSONResponse, 0, len(rows))
	for _, c := range rows {
		list = append(list, api.ChannelBinding{Id: c.ID, Address: c.Address, Platform: api.ChannelBindingPlatform(c.Platform), Version: c.Version, TargetSessionId: c.TargetSessionID, AccountId: c.AccountID})
	}
	return list, nil
}

func (h *handler) SetChannelTarget(ctx context.Context, req api.SetChannelTargetRequestObject) (api.SetChannelTargetResponseObject, error) {
	b := req.Body
	if b == nil || b.ExpectedVersion == nil || *b.ExpectedVersion < 0 {
		return nil, errInvalid
	}
	var id int64
	switch {
	case b.BotId != nil && b.ProjectId == nil && b.TargetSessionId == nil:
		main, err := h.Sessions.Main(ctx, *b.BotId)
		if err != nil {
			return nil, err
		}
		id = main.ID
	case b.ProjectId != nil && b.BotId == nil && b.TargetSessionId == nil:
		project, err := h.Bots.Project(ctx, *b.ProjectId)
		if err != nil {
			return nil, err
		}
		id = project.MainSessionID
	case b.TargetSessionId != nil && b.BotId == nil && b.ProjectId == nil:
		id = *b.TargetSessionId
	default:
		return nil, errInvalid
	}
	if id <= 0 {
		return nil, errInvalid
	}
	if err := h.Pairing.SetChannelTarget(ctx, b.ChannelId, *b.ExpectedVersion, id); err != nil {
		return nil, err
	}
	return api.SetChannelTarget204Response{}, nil
}

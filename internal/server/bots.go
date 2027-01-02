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
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/prompts"
)

func (h *handler) ListBotTemplates(_ context.Context, _ api.ListBotTemplatesRequestObject) (api.ListBotTemplatesResponseObject, error) {
	return api.ListBotTemplates200JSONResponse{Templates: prompts.Templates()}, nil
}

func (h *handler) UpdateBotTemplate(ctx context.Context, req api.UpdateBotTemplateRequestObject) (api.UpdateBotTemplateResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	body := req.Body
	r := bot.TemplateRequest{Action: bot.TemplateAction(body.Action)}
	if body.TemplateId != nil {
		r.TemplateID = *body.TemplateId
	}
	if body.ExpectedVersion != nil {
		r.ExpectedVersion = *body.ExpectedVersion
	}
	if body.ExpectedInstructionsHash != nil {
		r.ExpectedInstructionsHash = *body.ExpectedInstructionsHash
	}
	updated, err := h.Bots.UpdateTemplate(ctx, req.BotId, r)
	if err != nil {
		if errors.Is(err, bot.ErrConflict) {
			return api.UpdateBotTemplate409JSONResponse{Error: err.Error()}, nil
		}
		return nil, err
	}
	return api.UpdateBotTemplate200JSONResponse(updated), nil
}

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
		TemplateID:       b.TemplateId,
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

func channelBinding(c sqlc.ListChannelsRow) api.ChannelBinding {
	target := api.ChannelTarget{Type: "bot", Id: c.BotID}
	if c.ProjectID.Valid {
		target = api.ChannelTarget{Type: "project", Id: c.ProjectID.String}
	}
	return api.ChannelBinding{Id: c.ID, Platform: api.ChannelPlatform(c.Platform), Version: c.Version, Target: target, AccountId: c.AccountID}
}

func (h *handler) ListChannels(ctx context.Context, _ api.ListChannelsRequestObject) (api.ListChannelsResponseObject, error) {
	rows, err := h.Pairing.List(ctx)
	if err != nil {
		return nil, err
	}
	list := make(api.ListChannels200JSONResponse, 0, len(rows))
	for _, c := range rows {
		list = append(list, channelBinding(c))
	}
	return list, nil
}

func (h *handler) channelMain(ctx context.Context, t api.ChannelTarget) (int64, error) {
	if t.Id == "" {
		return 0, errInvalid
	}
	switch t.Type {
	case "bot":
		m, err := h.Sessions.Main(ctx, t.Id)
		return m.ID, err
	case "project":
		p, err := h.Bots.Project(ctx, t.Id)
		if err != nil {
			return 0, err
		}
		return p.MainSessionID, nil
	}
	return 0, errInvalid
}

func (h *handler) CreateChannel(ctx context.Context, req api.CreateChannelRequestObject) (api.CreateChannelResponseObject, error) {
	b := req.Body
	if b == nil || !b.Platform.Valid() {
		return nil, errInvalid
	}
	main, err := h.channelMain(ctx, b.Target)
	if err != nil {
		return nil, err
	}
	c, err := h.Pairing.Create(ctx, string(b.Platform), main)
	if err != nil {
		return nil, err
	}
	return api.CreateChannel201JSONResponse{Id: c.ID, Platform: b.Platform, Target: b.Target, Version: c.Version}, nil
}

func (h *handler) GetChannelSettings(ctx context.Context, req api.GetChannelSettingsRequestObject) (api.GetChannelSettingsResponseObject, error) {
	c, err := h.Pairing.Binding(ctx, req.ChannelId)
	if err != nil {
		return nil, err
	}
	view := api.GetChannelSettings200JSONResponse{Binding: channelBinding(c)}
	switch c.Platform {
	case "telegram":
		v, e := h.Telegram.View(ctx, c.ID)
		view.Telegram, err = &v, e
	case "feishu":
		v, e := h.Feishu.View(ctx, c.ID)
		view.Feishu, err = &v, e
	case "wechat":
		v, e := h.Wechat.View(ctx, c.ID)
		view.Wechat, err = &v, e
	}
	return view, err
}

func (h *handler) SetChannelTarget(ctx context.Context, req api.SetChannelTargetRequestObject) (api.SetChannelTargetResponseObject, error) {
	b := req.Body
	if b == nil || b.ExpectedVersion < 1 {
		return nil, errInvalid
	}
	main, err := h.channelMain(ctx, b.Target)
	if err != nil {
		return nil, err
	}
	if err = h.Pairing.SetChannelTarget(ctx, req.ChannelId, b.ExpectedVersion, main); err != nil {
		return nil, err
	}
	return api.SetChannelTarget204Response{}, nil
}

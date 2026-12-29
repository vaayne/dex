package server

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/notify"
	"github.com/vaayne/dex/internal/settings"
)

func (h *accountHandler) ListProviderModels(ctx context.Context, req api.ListProviderModelsRequestObject) (api.ListProviderModelsResponseObject, error) {
	b := req.Body
	if b == nil || deref(b.Command) != "" || deref(b.Args) != "" || deref(b.RunnerId) != "" {
		return nil, errInvalid
	}
	if dirID := strings.TrimSpace(deref(b.DirectoryId)); dirID != "" {
		if requester(ctx).role != "admin" {
			return nil, errInvalid
		}
		return providerModelsView(b.Api, h.Settings.ListDirectoryModels(dirID, b.Api)), nil
	}
	discover := account.DiscoverProviderModels
	if requester(ctx).role == "admin" {
		discover = account.DiscoverAdminProviderModels
	}
	models, err := discover(ctx, sqlc.New(h.AccountDB), h.Settings.Catalog(), h.AccountProviderTransport, accountID(ctx), engine.ProviderSettings{
		ID: deref(b.ProviderId), API: b.Api, BaseURL: strings.TrimSpace(deref(b.BaseUrl)), APIKey: strings.TrimSpace(deref(b.ApiKey)),
	})
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, account.ErrDenied):
		return nil, err
	case errors.Is(err, account.ErrProviderEndpoint):
		return nil, fmt.Errorf("%w: %w", errInvalid, err)
	case errors.Is(err, account.ErrProviderDiscovery):
		return nil, fmt.Errorf("%w: %w", errInvalid, err)
	case err != nil:
		return nil, err
	}
	return providerModelsView(b.Api, models), nil
}

func (h *accountHandler) GetProviderQuota(ctx context.Context, req api.GetProviderQuotaRequestObject) (api.GetProviderQuotaResponseObject, error) {
	_, err := sqlc.New(h.AccountDB).GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{ID: req.ProviderId, UserID: accountID(ctx)})
	if err != nil {
		return nil, err
	}
	// Native HTTP providers have no quota contract. Host runtime quota is unavailable here.
	return api.GetProviderQuota200JSONResponse{Windows: []engine.CLIQuotaWindow{}}, nil
}

func (h *accountHandler) refreshAccountProviders(ctx context.Context, user string) {
	if h.AccountChat == nil {
		return
	}
	if chat, err := h.AccountChat(user); err == nil {
		_ = chat.RefreshProviders(ctx)
	}
}

func (h *accountHandler) DeleteProvider(ctx context.Context, req api.DeleteProviderRequestObject) (api.DeleteProviderResponseObject, error) {
	user := accountID(ctx)
	if err := account.DeleteProvider(ctx, h.AccountDB, user, req.ProviderId); err != nil {
		return nil, err
	}
	h.providerErrors.Delete(req.ProviderId)
	h.refreshAccountProviders(ctx, user)
	h.Changes.PublishFor(user, change.TopicSettings)
	return api.DeleteProvider200JSONResponse(ok), nil
}

func (h *accountHandler) SetContextWindow(ctx context.Context, req api.SetContextWindowRequestObject) (api.SetContextWindowResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	window, err := parseContextWindow(req.Body.ContextWindow)
	if err != nil {
		return nil, err
	}
	v := sql.NullInt64{}
	if window != nil {
		v = sql.NullInt64{Int64: int64(*window), Valid: true}
	}
	user := accountID(ctx)
	n, err := sqlc.New(h.AccountDB).SetAccountContextWindow(ctx, sqlc.SetAccountContextWindowParams{UserID: user, ContextWindow: v})
	if err := accountPreferenceWrite(n, err); err != nil {
		return nil, err
	}
	h.Changes.PublishFor(user, change.TopicSettings)
	return api.SetContextWindow204Response{}, nil
}

func (h *accountHandler) SetQuietHours(ctx context.Context, req api.SetQuietHoursRequestObject) (api.SetQuietHoursResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	b := *req.Body
	if err := notify.ValidateQuietHours(notify.QuietHours{Start: b.Start, End: b.End, Timezone: b.Timezone}); err != nil {
		return nil, fmt.Errorf("%w: %w", errInvalid, err)
	}
	user := accountID(ctx)
	n, err := sqlc.New(h.AccountDB).SetAccountQuietHours(ctx, sqlc.SetAccountQuietHoursParams{
		UserID: user, QuietHoursStart: b.Start, QuietHoursEnd: b.End, QuietHoursTimezone: b.Timezone,
	})
	if err := accountPreferenceWrite(n, err); err != nil {
		return nil, err
	}
	h.Changes.PublishFor(user, change.TopicSettings)
	return api.SetQuietHours200JSONResponse(b), nil
}

func (h *accountHandler) SetProviderGroups(ctx context.Context, req api.SetProviderGroupsRequestObject) (api.SetProviderGroupsResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	user := accountID(ctx)
	tx, err := h.AccountDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	if err := q.LockTaskWriter(ctx); err != nil {
		return nil, err
	}
	runtimes := map[string]string{}
	for _, group := range *req.Body {
		for _, id := range group.Members {
			p, err := q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{ID: id, UserID: user})
			if errors.Is(err, sql.ErrNoRows) {
				return nil, sql.ErrNoRows
			}
			if err != nil {
				return nil, err
			}
			if p.Api == "oar" {
				runtimes[id] = p.Args
			}
		}
	}
	if err := settings.ValidateProviderGroups(*req.Body, runtimes); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(*req.Body)
	if err != nil {
		return nil, err
	}
	n, err := q.SetAccountProviderGroups(ctx, sqlc.SetAccountProviderGroupsParams{UserID: user, ProviderGroups: string(raw)})
	if err := accountPreferenceWrite(n, err); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	h.Changes.PublishFor(user, change.TopicSettings)
	return api.SetProviderGroups204Response{}, nil
}

func accountPreferenceWrite(rows int64, err error) error {
	if err == nil && rows == 0 {
		return account.ErrDenied
	}
	return err
}

func (h *accountHandler) PutBotAvatarImage(ctx context.Context, req api.PutBotAvatarImageRequestObject) (api.PutBotAvatarImageResponseObject, error) {
	user := accountID(ctx)
	owned, err := sqlc.New(h.AccountDB).GetBot(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	if owned.OwnerID != user || owned.DeletedAt.Valid {
		return nil, sql.ErrNoRows
	}
	data, err := readAvatar(req.Body)
	if err != nil {
		return nil, err
	}
	kind, err := bot.AvatarImageType(data)
	if err != nil {
		return nil, err
	}
	tx, err := h.AccountDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	row, err := q.ActivateAccountBotAvatar(ctx, sqlc.ActivateAccountBotAvatarParams{ID: req.BotId, UserID: user})
	if err != nil {
		return nil, err
	}
	if err := q.SetBotAvatarImage(ctx, sqlc.SetBotAvatarImageParams{BotID: row.ID, Data: data, ContentType: kind}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	h.Changes.PublishFor(user, change.TopicBots)
	return api.PutBotAvatarImage200JSONResponse(accountBot(row, user)), nil
}

func (h *accountHandler) GetBotAvatarImage(ctx context.Context, req api.GetBotAvatarImageRequestObject) (api.GetBotAvatarImageResponseObject, error) {
	image, err := sqlc.New(h.AccountDB).GetAccountBotAvatar(ctx, sqlc.GetAccountBotAvatarParams{BotID: req.BotId, UserID: accountID(ctx)})
	if err != nil {
		return nil, err
	}
	return avatarResponse(image.Data, image.ContentType), nil
}

package server

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
)

// accountRoutes authenticates the caller and admits only the scoped methods.
type accountHandler struct{ *handler }

func accountID(ctx context.Context) string {
	u, _ := ctx.Value(accountKey{}).(sqlc.AuthenticateUserRow)
	return u.ID
}

func (h *accountHandler) ListBots(ctx context.Context, _ api.ListBotsRequestObject) (api.ListBotsResponseObject, error) {
	rows, err := sqlc.New(h.AccountDB).VisibleBots(ctx, accountID(ctx))
	if err != nil {
		return nil, err
	}
	out := api.ListBots200JSONResponse{Bots: []api.Bot{}}
	for _, b := range rows {
		out.Bots = append(out.Bots, api.Bot{ID: b.ID, Name: b.Name})
	}
	return out, nil
}

func (h *accountHandler) GetBot(ctx context.Context, req api.GetBotRequestObject) (api.GetBotResponseObject, error) {
	q := sqlc.New(h.AccountDB)
	if _, err := q.HistoryWorkspace(ctx, sqlc.HistoryWorkspaceParams{UserID: accountID(ctx), BotID: req.BotId}); err != nil {
		return nil, err
	}
	b, err := q.GetBot(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	return api.GetBot200JSONResponse(accountBot(b, accountID(ctx))), nil
}

func (h *accountHandler) ListModels(ctx context.Context, req api.ListModelsRequestObject) (api.ListModelsResponseObject, error) {
	rows, err := sqlc.New(h.AccountDB).ChatProviders(ctx, accountID(ctx))
	if err != nil {
		return nil, err
	}
	out := api.ListModels200JSONResponse{Models: []api.Model{}}
	for _, p := range rows {
		if p.ID == deref(req.Params.ExcludeProvider) {
			continue
		}
		for id := range strings.SplitSeq(p.Models, ",") {
			out.Models = append(out.Models, api.Model{Provider: p.ID, Id: id, Name: id, Input: []api.ModelInput{"text"}, ThinkingLevels: []api.ThinkingLevel{}})
		}
	}
	return out, nil
}

func (h *accountHandler) main(ctx context.Context, bot string, id int64) (api.Session, error) {
	user := accountID(ctx)
	q := sqlc.New(h.AccountDB)
	s, err := q.PersonalSession(ctx, sqlc.PersonalSessionParams{UserID: user, BotID: bot, ChannelKey: "main"})
	if err != nil {
		return api.Session{}, err
	}
	if s.ID != id {
		return api.Session{}, sql.ErrNoRows
	}
	_, err = q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: user, BotID: bot})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return api.Session{}, err
	}
	return api.Session{Id: s.ID, Main: true, Channel: api.SessionChannelWeb, ReadOnly: new(err != nil), CreatedAt: s.CreatedAt, UpdatedAt: s.CreatedAt, Settings: session.Settings{Provider: s.ModelProvider, ModelID: s.ModelID}}, nil
}

func (h *accountHandler) GetMainSession(ctx context.Context, req api.GetMainSessionRequestObject) (api.GetMainSessionResponseObject, error) {
	q := sqlc.New(h.AccountDB)
	user := accountID(ctx)
	_, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: user, BotID: req.BotId})
	var s sqlc.Session
	switch {
	case err == nil:
		s, err = q.EnsurePersonalMain(ctx, sqlc.EnsurePersonalMainParams{UserID: user, BotID: req.BotId, CreatedAt: time.Now().UnixMilli()})
	case errors.Is(err, sql.ErrNoRows):
		s, err = q.PersonalSession(ctx, sqlc.PersonalSessionParams{UserID: user, BotID: req.BotId, ChannelKey: "main"})
	}
	if err != nil {
		return nil, err
	}
	view, err := h.main(ctx, req.BotId, s.ID)
	return api.GetMainSession200JSONResponse(view), err
}

func (h *accountHandler) GetSession(ctx context.Context, req api.GetSessionRequestObject) (api.GetSessionResponseObject, error) {
	view, err := h.main(ctx, req.BotId, req.SessionId)
	return api.GetSession200JSONResponse(view), err
}

func (h *accountHandler) SetSessionSettings(ctx context.Context, req api.SetSessionSettingsRequestObject) (api.SetSessionSettingsResponseObject, error) {
	if req.Body == nil || req.Body.ThinkingLevel != "" {
		return nil, errInvalid
	}
	q := sqlc.New(h.AccountDB)
	user := accountID(ctx)
	runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: user, BotID: req.BotId})
	if err != nil {
		return nil, err
	}
	if _, err = q.HTTPAccount(ctx, sqlc.HTTPAccountParams{UserID: user, RuntimeID: runtime, ProviderID: req.Body.Provider}); err != nil {
		return nil, err
	}
	n, err := q.SaveMainModel(ctx, sqlc.SaveMainModelParams{UserID: user, BotID: req.BotId, SessionID: req.SessionId, Provider: req.Body.Provider, Model: req.Body.ModelID})
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, account.ErrDenied
	}
	view, err := h.main(ctx, req.BotId, req.SessionId)
	return api.SetSessionSettings200JSONResponse(view), err
}

func (h *accountHandler) SendMessage(ctx context.Context, req api.SendMessageRequestObject) (api.SendMessageResponseObject, error) {
	if req.Body == nil || len(derefSlice(req.Body.Attachments)) != 0 || req.Body.AnswersQuestionId != nil || req.Body.Mode != nil && *req.Body.Mode != "followUp" {
		return nil, errInvalid
	}
	s, err := h.main(ctx, req.BotId, req.SessionId)
	if err != nil {
		return nil, err
	}
	if *s.ReadOnly {
		return nil, account.ErrDenied
	}
	msg, err := h.message(context.WithValue(ctx, botKey{}, req.BotId), *req.Body)
	if err != nil {
		return nil, err
	}
	chat, err := h.AccountChat(accountID(ctx))
	if err != nil {
		return nil, err
	}
	_, err = chat.Send(ctx, req.BotId, msg.ID, msg.Content, engine.ModelRef{Provider: s.Settings.Provider, ModelID: s.Settings.ModelID})
	if err != nil {
		return nil, err
	}
	return api.SendMessage202JSONResponse{SubmissionId: msg.ID}, nil
}

func (h *accountHandler) GetSessionHistory(ctx context.Context, req api.GetSessionHistoryRequestObject) (api.GetSessionHistoryResponseObject, error) {
	if req.Params.Before == nil || *req.Params.Before < 1 || req.Params.BeforeNotification != nil {
		return nil, errInvalid
	}
	limit := 100
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	if limit < 1 || limit > 200 {
		return nil, errInvalid
	}
	if _, err := h.main(ctx, req.BotId, req.SessionId); err != nil {
		return nil, err
	}
	chat, err := h.AccountChat(accountID(ctx))
	if err != nil {
		return nil, err
	}
	page, err := chat.History(ctx, req.BotId, *req.Params.Before, limit)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(page)
	if err != nil {
		return nil, err
	}
	var out api.GetSessionHistory200JSONResponse
	if err = json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

package server

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/live"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/settings"
)

// accountRoutes authenticates the caller and admits only the scoped methods.
type accountHandler struct{ *handler }

func accountID(ctx context.Context) string {
	u := requester(ctx)
	if u.id == "" {
		return ""
	}
	return u.id
}

func (h *accountHandler) ListBots(ctx context.Context, _ api.ListBotsRequestObject) (api.ListBotsResponseObject, error) {
	user := accountID(ctx)
	rows, err := sqlc.New(h.AccountDB).VisibleBots(ctx, user)
	if err != nil {
		return nil, err
	}
	out := api.ListBots200JSONResponse{Bots: []api.Bot{}}
	for _, b := range rows {
		view := api.Bot{ID: b.ID, Name: b.Name, Avatar: b.Avatar, Provider: b.ModelProvider, ModelID: b.ModelID}
		if b.OwnerID == user {
			view.Instructions = b.Instructions
			view.FallbackProvider, view.FallbackModelID = b.FallbackProvider, b.FallbackModelID
			view.ThinkingLevel = b.ThinkingLevel
			view.Workdir = bot.Workdir{RunnerID: b.RunnerID, Path: b.Cwd}
			if b.ContextWindow.Valid {
				view.ContextWindow = new(int(b.ContextWindow.Int64))
			}
		}
		activity := &bot.Activity{
			MainSessionID:      b.MainSessionID,
			ActiveSessions:     b.ActiveSessions,
			EnabledAutomations: b.EnabledAutomations,
			AutomationFailed:   b.AutomationFailed == 1,
		}
		if h.RunningChannelCount != nil {
			activity.RunningChannels = h.RunningChannelCount(b.RuntimeID)
		} else if h.Bots != nil && h.Bots.RunningChannelCount != nil {
			activity.RunningChannels = h.Bots.RunningChannelCount(b.RuntimeID)
		}
		view.Activity = activity
		out.Bots = append(out.Bots, view)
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
	user := accountID(ctx)
	q := sqlc.New(h.AccountDB)
	if h.AccountChat != nil {
		chat, err := h.AccountChat(user)
		if err != nil {
			return nil, err
		}
		available, err := chat.AvailableModels(ctx)
		if err != nil {
			return nil, err
		}
		var groups []db.ProviderGroup
		if prefs, err := q.GetAccountPreferences(ctx, user); err == nil && prefs.ProviderGroups != "" {
			if err := json.Unmarshal([]byte(prefs.ProviderGroups), &groups); err != nil {
				return nil, err
			}
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		choices := settings.ProjectModelChoices(groups, available, deref(req.Params.ExcludeProvider))
		out := api.ListModels200JSONResponse{Models: make([]api.Model, len(choices))}
		for i, m := range choices {
			item := api.Model{
				Provider: m.Provider, Id: m.ID, Name: m.Name, Reasoning: m.Reasoning,
				Input: convert[api.ModelInput](m.Input), ThinkingLevels: convert[api.ThinkingLevel](m.ThinkingLevels),
			}
			if m.Runtime != "" {
				item.GroupRuntime, item.GroupMembers = new(m.Runtime), new(m.Members)
			}
			if m.ContextWindow > 0 {
				item.ContextWindow = new(m.ContextWindow)
			}
			if m.MaxOutputTokens > 0 {
				item.MaxOutputTokens = new(m.MaxOutputTokens)
			}
			out.Models[i] = item
		}
		return out, nil
	}
	rows, err := q.ChatProviders(ctx, user)
	if err != nil {
		return nil, err
	}
	out := api.ListModels200JSONResponse{Models: []api.Model{}}
	for _, p := range rows {
		if p.ID == deref(req.Params.ExcludeProvider) {
			continue
		}
		if p.Models == "" {
			if p.DirectoryID != "" && requester(ctx).role == "admin" {
				for _, m := range h.Settings.ListDirectoryModels(p.DirectoryID, p.Api) {
					input := []api.ModelInput{"text"}
					if m.SupportsImages {
						input = append(input, "image")
					}
					out.Models = append(out.Models, api.Model{Provider: p.ID, Id: m.ID, Name: m.Name, Input: input, ThinkingLevels: []api.ThinkingLevel{}})
				}
			}
			continue
		}
		for id := range strings.SplitSeq(p.Models, ",") {
			out.Models = append(out.Models, api.Model{Provider: p.ID, Id: id, Name: id, Input: []api.ModelInput{"text"}, ThinkingLevels: []api.ThinkingLevel{}})
		}
	}
	personalCLI, err := q.ListAccountCLIProviders(ctx, user)
	if err != nil {
		return nil, err
	}
	for _, p := range personalCLI {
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
	s, err := q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{UserID: user, BotID: bot, ChannelKey: "main"})
	if err != nil {
		return api.Session{}, err
	}
	if s.ID != id {
		return api.Session{}, sql.ErrNoRows
	}
	binding, err := q.AccountSessionRunnerEnrollment(ctx, s.ID)
	if err != nil {
		return api.Session{}, err
	}
	readOnly := false
	if _, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: user, BotID: bot}); errors.Is(err, sql.ErrNoRows) {
		readOnly = true
	} else if err != nil {
		return api.Session{}, err
	} else if s.ModelID != "" || binding != "" {
		restricted, err := h.accountSessionReadOnly(ctx, bot, s.ID)
		if err != nil {
			return api.Session{}, err
		}
		readOnly = restricted
	}
	view, err := h.Sessions.Get(ctx, bot, id)
	if err != nil {
		return api.Session{}, err
	}
	out := sessionView(view)
	out.ReadOnly = new(readOnly)
	accountSessionLocation(ctx, &out, s, binding, !readOnly && view.RunnerEditable)
	h.sessionActivities(ctx, []sessionActivitySource{{owner: bot, Session: view}})[0].apply(&out)
	return out, nil
}

func (h *accountHandler) GetMainSession(ctx context.Context, req api.GetMainSessionRequestObject) (api.GetMainSessionResponseObject, error) {
	q := sqlc.New(h.AccountDB)
	user := accountID(ctx)
	_, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: user, BotID: req.BotId})
	var s sqlc.Session
	switch {
	case err == nil:
		s, err = q.EnsureSession(ctx, sqlc.EnsureSessionParams{UserID: user, BotID: req.BotId, ChannelKey: "main", CreatedAt: time.Now().UnixMilli()})
	case errors.Is(err, sql.ErrNoRows):
		s, err = q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{UserID: user, BotID: req.BotId, ChannelKey: "main"})
	}
	if err != nil {
		return nil, err
	}
	view, err := h.main(ctx, req.BotId, s.ID)
	return api.GetMainSession200JSONResponse(view), err
}

func (h *accountHandler) GetSession(ctx context.Context, req api.GetSessionRequestObject) (api.GetSessionResponseObject, error) {
	out, err := h.accountSession(ctx, req.BotId, req.SessionId)
	return api.GetSession200JSONResponse(out), err
}

func accountSessionLocation(ctx context.Context, out *api.Session, s sqlc.Session, binding string, editable bool) {
	out.RunnerEditable = editable
	if binding != "" || requester(ctx).role == "admin" && s.UserID == accountID(ctx) {
		out.RunnerId, out.Cwd = optional(s.RunnerID), s.Cwd
	} else {
		out.RunnerId, out.Cwd = nil, ""
	}
}

func (h *accountHandler) accountSession(ctx context.Context, bot string, id int64) (api.Session, error) {
	q := sqlc.New(h.AccountDB)
	s, err := q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{SessionID: id, UserID: accountID(ctx), BotID: bot})
	if err != nil {
		return api.Session{}, err
	}
	if s.ChannelKey == "main" {
		return h.main(ctx, bot, s.ID)
	}
	if _, err := q.HistoryWorkspace(ctx, sqlc.HistoryWorkspaceParams{UserID: s.UserID, BotID: s.BotID}); err != nil {
		return api.Session{}, err
	}
	readOnly, err := h.accountRowReadOnly(ctx, s)
	if err != nil {
		return api.Session{}, err
	}
	view, err := h.Sessions.Get(ctx, bot, s.ID)
	if err != nil {
		return api.Session{}, err
	}
	binding, err := q.AccountSessionRunnerEnrollment(ctx, s.ID)
	if err != nil {
		return api.Session{}, err
	}
	out := sessionView(view)
	if h.AccountChat != nil {
		if chat, err := h.AccountChat(s.UserID); err == nil {
			usage, handoff, provider := chat.CLIDetails(ctx, s, view.EffectiveProvider(), view.EffectiveModelID())
			if handoff {
				out.CliHandoff = new(true)
			}
			out.CliUsage = usage
			out.CliProviderId = optional(provider)
		}
	}
	accountSessionLocation(ctx, &out, s, binding, !readOnly && view.RunnerEditable)
	h.sessionActivities(ctx, []sessionActivitySource{{owner: s.BotID, Session: view}})[0].apply(&out)
	out.ReadOnly = new(readOnly)
	return out, nil
}

func (h *accountHandler) SetSessionSettings(ctx context.Context, req api.SetSessionSettingsRequestObject) (api.SetSessionSettingsResponseObject, error) {
	view, err := h.saveModel(ctx, req)
	return api.SetSessionSettings200JSONResponse(view), err
}

func (h *accountHandler) saveModel(ctx context.Context, req api.SetSessionSettingsRequestObject) (api.Session, error) {
	if req.Body == nil || !api.ThinkingLevel(req.Body.ThinkingLevel).Valid() {
		return api.Session{}, errInvalid
	}
	tx, err := h.AccountDB.BeginTx(ctx, nil)
	if err != nil {
		return api.Session{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	if err := q.LockTaskWriter(ctx); err != nil {
		return api.Session{}, err
	}
	user := accountID(ctx)
	if req.Body.ModelID != "" || req.Body.Provider != "" {
		if req.Body.ModelID == "" {
			return api.Session{}, errInvalid
		}
		if h.AccountChat != nil {
			if groups, gErr := settings.ReadAccountProviderGroups(ctx, q, user); gErr == nil && slices.ContainsFunc(groups, func(g db.ProviderGroup) bool {
				return slices.Contains(g.Members, req.Body.Provider)
			}) {
				chat, chatErr := h.AccountChat(user)
				if chatErr != nil {
					return api.Session{}, chatErr
				}
				available, mErr := chat.AvailableModels(ctx)
				if mErr != nil {
					return api.Session{}, mErr
				}
				resolved, rErr := settings.ResolveModelChoice(groups, available, req.Body.Provider, req.Body.ModelID, req.Body.ThinkingLevel)
				if rErr != nil {
					return api.Session{}, fmt.Errorf("%w: %w", errInvalid, rErr)
				}
				req.Body.Provider = resolved
			}
		}
		models, err := q.ChatProviders(ctx, user)
		if err != nil {
			return api.Session{}, err
		}
		httpModel := slices.ContainsFunc(models, func(p sqlc.ChatProvidersRow) bool {
			return p.ID == req.Body.Provider && slices.Contains(strings.Split(p.Models, ","), req.Body.ModelID)
		})
		if !httpModel {
			if err := h.checkPersonalCLISelection(ctx, q, user, req); err != nil {
				return api.Session{}, err
			}
		}
	}
	n, err := q.SaveAccountSessionModel(ctx, sqlc.SaveAccountSessionModelParams{
		UserID: user, BotID: req.BotId, SessionID: req.SessionId, Provider: req.Body.Provider, Model: req.Body.ModelID,
		ThinkingLevel: req.Body.ThinkingLevel,
	})
	if err != nil {
		return api.Session{}, err
	}
	if n != 1 {
		if _, checkErr := q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{UserID: user, BotID: req.BotId, SessionID: req.SessionId}); errors.Is(checkErr, sql.ErrNoRows) {
			return api.Session{}, sql.ErrNoRows
		}
		return api.Session{}, account.ErrDenied
	}
	if err := tx.Commit(); err != nil {
		return api.Session{}, err
	}
	return h.accountSession(ctx, req.BotId, req.SessionId)
}

func (h *accountHandler) SendMessage(ctx context.Context, req api.SendMessageRequestObject) (api.SendMessageResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	msg, err := parseMessageInput(*req.Body)
	if err != nil {
		return nil, err
	}
	user := accountID(ctx)
	q := sqlc.New(h.AccountDB)
	if _, err := q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{UserID: user, BotID: req.BotId, SessionID: req.SessionId}); err != nil {
		return nil, err
	}
	chat, err := h.AccountChat(user)
	if err != nil {
		return nil, err
	}
	store, err := chat.Uploads(ctx, req.BotId, true)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, account.ErrDenied
	}
	if err != nil {
		return nil, err
	}
	msg.Attachments, err = resolveAttachments(store, derefSlice(req.Body.Attachments))
	if err != nil {
		return nil, err
	}
	if err := h.Sessions.SendAccountWeb(ctx, user, req.BotId, req.SessionId, msg, chat.PinWeb); err != nil {
		return nil, err
	}
	return api.SendMessage202JSONResponse{SubmissionId: msg.ID}, nil
}

func (h *accountHandler) GetSessionHistory(ctx context.Context, req api.GetSessionHistoryRequestObject) (api.GetSessionHistoryResponseObject, error) {
	before, beforeNotice := req.Params.Before, req.Params.BeforeNotification
	limit := 100
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	if req.SessionId < 1 || (before == nil && beforeNotice == nil) ||
		(before != nil && *before < 1) || (beforeNotice != nil && *beforeNotice == "") || limit < 1 || limit > 200 {
		return nil, errInvalid
	}
	user := accountID(ctx)
	out := api.GetSessionHistory200JSONResponse{Items: []api.Item{}}
	if before != nil {
		chat, err := h.AccountChat(user)
		if err != nil {
			return nil, err
		}
		page, err := chat.SessionHistory(ctx, req.BotId, req.SessionId, *before, limit)
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(page)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, err
		}
	}
	if beforeNotice != nil {
		q := sqlc.New(h.AccountDB)
		if _, err := q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{UserID: user, BotID: req.BotId, SessionID: req.SessionId}); err != nil {
			return nil, err
		}
		page, err := h.Sessions.AccountTimelineNotifications(ctx, user, req.BotId, req.SessionId, *beforeNotice, 0, limit)
		if err != nil {
			return nil, err
		}
		attachTimelineNotifications(&out, page)
	}
	return out, nil
}

func (h *accountHandler) WatchSession(ctx context.Context, req api.WatchSessionRequestObject) (api.WatchSessionResponseObject, error) {
	if req.SessionId < 1 {
		return nil, errInvalid
	}
	chat, err := h.AccountChat(accountID(ctx))
	if err != nil {
		return nil, err
	}
	verify, ok := ctx.Value(streamCheckKey{}).(func(context.Context) error)
	if !ok {
		return nil, account.ErrDenied
	}
	watch, err := chat.WatchSession(ctx, req.BotId, req.SessionId)
	if errors.Is(err, engine.ErrModelsPending) {
		return api.WatchSession200TexteventStreamResponse{Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	if err != nil {
		return nil, err
	}
	user := accountID(ctx)
	notices := func(ctx context.Context, after int64, limit int) (session.NotificationPage, error) {
		return h.Sessions.AccountTimelineNotifications(ctx, user, req.BotId, req.SessionId, "", after, limit)
	}
	return api.WatchSession200TexteventStreamResponse{Body: live.OpenAccountTranscript(ctx, watch, verify, notices)}, nil
}

func (h *accountHandler) PatchSessionSettings(ctx context.Context, req api.PatchSessionSettingsRequestObject) (api.PatchSessionSettingsResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	s, err := h.accountSession(ctx, req.BotId, req.SessionId)
	if err != nil {
		return nil, err
	}
	next := req.Body.Apply(s.Settings)
	view, err := h.saveModel(ctx, api.SetSessionSettingsRequestObject{BotId: req.BotId, SessionId: req.SessionId, Body: &next})
	return api.PatchSessionSettings200JSONResponse(view), err
}

func (h *accountHandler) AbortSession(ctx context.Context, req api.AbortSessionRequestObject) (api.AbortSessionResponseObject, error) {
	user := accountID(ctx)
	s, err := sqlc.New(h.AccountDB).AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{
		SessionID: req.SessionId, UserID: user, BotID: req.BotId,
	})
	if err != nil {
		return nil, err
	}
	if s.ChannelKey != session.MainKey && h.Sessions != nil {
		if err := h.Sessions.Stop(ctx, req.BotId, req.SessionId, req.Params.RunTarget); err != nil {
			return nil, err
		}
		return api.AbortSession200JSONResponse{Status: api.OkStatusOk}, nil
	}
	var target string
	if req.Params.RunTarget != nil {
		target = *req.Params.RunTarget
	}
	chat, err := h.AccountChat(user)
	if err != nil {
		return nil, err
	}
	if err = chat.StopSession(ctx, req.BotId, req.SessionId, target); err != nil {
		return nil, err
	}
	return api.AbortSession200JSONResponse{Status: api.OkStatusOk}, nil
}

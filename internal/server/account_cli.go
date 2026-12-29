package server

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/cliproc"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/settings"
)

func (h *accountHandler) savePersonalCLIProvider(ctx context.Context, req api.SetProviderRequestObject) (api.SetProviderResponseObject, error) {
	b := req.Body
	runtime, runnerID := deref(b.Args), strings.TrimSpace(deref(b.RunnerId))
	if runnerID == "" || strings.EqualFold(runnerID, runner.LocalID) {
		runnerID = runner.LocalID
	}
	if !resourceSlug.MatchString(runtime) ||
		deref(b.Command) != "" || deref(b.BaseUrl) != "" || deref(b.ApiKey) != "" {
		return nil, errInvalid
	}
	user := accountID(ctx)
	models := derefSlice(b.Models)
	if len(models) == 0 && requester(ctx).role != "admin" {
		if h.AccountChat == nil {
			return nil, engine.ErrInvalidInput
		}
		chat, err := h.AccountChat(user)
		if err != nil {
			return nil, err
		}
		listed, err := chat.OARModels(ctx, req.ProviderId, runnerID, runtime)
		if err != nil {
			return nil, err
		}
		for _, model := range listed {
			if model.ID == "" || strings.Contains(model.ID, ",") || strings.TrimSpace(model.ID) != model.ID {
				return nil, engine.ErrInvalidInput
			}
			models = append(models, model.ID)
		}
	}
	tx, err := h.AccountDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	if err := q.LockTaskWriter(ctx); err != nil {
		return nil, err
	}
	if runnerID == runner.LocalID {
		if _, err := q.AccountAdminEpoch(ctx, user); errors.Is(err, sql.ErrNoRows) {
			return nil, account.ErrDenied
		} else if err != nil {
			return nil, err
		}
	} else if _, err := runner.PersonalEnrollment(ctx, q, user, runnerID); err != nil {
		if errors.Is(err, runner.ErrRunnerCredential) {
			return nil, account.ErrDenied
		}
		return nil, err
	}
	p, err := q.SaveAccountCLIProvider(ctx, sqlc.SaveAccountCLIProviderParams{
		ID: req.ProviderId, UserID: user, Name: cmp.Or(strings.TrimSpace(deref(b.Name)), req.ProviderId),
		Args: runtime, RunnerID: runnerID, Models: strings.Join(models, ","), Now: time.Now().UnixMilli(),
	})
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	h.refreshAccountProviders(ctx, user)
	h.Changes.PublishFor(user, change.TopicSettings, change.TopicSessions)
	return api.SetProvider200JSONResponse(providerView(settings.Provider{
		ID: p.ID, Name: p.Name, API: p.Api, Args: p.Args, RunnerID: p.RunnerID, Models: models, ModelCount: len(models),
	})), nil
}

func (h *handler) accountCLIMCP(w http.ResponseWriter, r *http.Request) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !strings.HasPrefix(token, cliproc.CLIMCPTokenPrefix) && token != "" {
		if _, err := account.Authenticate(r.Context(), sqlc.New(h.AccountDB), token); err == nil {
			writeError(w, http.StatusForbidden, "account CLI tools require an active turn")
			return
		}
	}
	if h.CLIMCP == nil || !strings.HasPrefix(token, cliproc.CLIMCPTokenPrefix) {
		writeError(w, http.StatusUnauthorized, "account CLI tools require an active turn")
		return
	}
	var user string
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		who, err := account.Authenticate(r.Context(), sqlc.New(h.AccountDB), cookie.Value)
		if err != nil {
			writeError(w, http.StatusUnauthorized, signIn)
			return
		}
		user = who.ID
	}
	h.CLIMCP.ServeAccount(w, r, user)
}

func (h *accountHandler) checkPersonalCLISelection(ctx context.Context, q *sqlc.Queries, user string, req api.SetSessionSettingsRequestObject) error {
	p, err := q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: user, ID: req.Body.Provider})
	if err != nil {
		return err
	}
	if p.Api != "oar" || (p.Models != "" && !slices.Contains(strings.Split(p.Models, ","), req.Body.ModelID)) {
		return errInvalid
	}
	s, err := q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{UserID: user, BotID: req.BotId, SessionID: req.SessionId})
	if err != nil {
		return err
	}
	if cmp.Or(p.RunnerID, runner.LocalID) == runner.LocalID {
		if _, err := q.AccountAdminEpoch(ctx, user); errors.Is(err, sql.ErrNoRows) {
			return account.ErrDenied
		} else if err != nil {
			return err
		}
		if s.RunnerID == runner.LocalID {
			return nil
		}
		if s.RunnerID != "" {
			if _, err := runner.PersonalEnrollment(ctx, q, user, s.RunnerID); err == nil {
				return nil
			}
			return account.ErrDenied
		}
		bot, err := q.GetBot(ctx, s.BotID)
		if err != nil {
			return err
		}
		if bot.OwnerID != user || cmp.Or(bot.RunnerID, runner.LocalID) != runner.LocalID {
			return account.ErrDenied
		}
		return nil
	}
	if s.RunnerID == "" || s.RunnerID != p.RunnerID {
		if _, err := q.AccountAdminEpoch(ctx, user); errors.Is(err, sql.ErrNoRows) {
			return account.ErrDenied
		} else if err != nil {
			return err
		}
		if _, err := runner.PersonalEnrollment(ctx, q, user, p.RunnerID); err != nil {
			return account.ErrDenied
		}
		return nil
	}
	bound, err := q.AccountSessionRunnerEnrollment(ctx, s.ID)
	if err != nil {
		return err
	}
	current, err := runner.PersonalEnrollment(ctx, q, user, s.RunnerID)
	if err != nil || bound == "" || bound != current {
		return account.ErrDenied
	}
	return nil
}

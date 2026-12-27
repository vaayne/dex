package server

import (
	"cmp"
	"context"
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
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/settings"
)

func (h *accountHandler) savePersonalCLIProvider(ctx context.Context, req api.SetProviderRequestObject) (api.SetProviderResponseObject, error) {
	b := req.Body
	runtime, runnerID := deref(b.Args), deref(b.RunnerId)
	if !resourceSlug.MatchString(runtime) || runnerID == "" || runnerID == runner.LocalID ||
		deref(b.Command) != "" || deref(b.BaseUrl) != "" || deref(b.ApiKey) != "" {
		return nil, errInvalid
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
	user := accountID(ctx)
	if _, err := runner.PersonalEnrollment(ctx, q, user, runnerID); err != nil {
		if errors.Is(err, runner.ErrRunnerCredential) {
			return nil, account.ErrDenied
		}
		return nil, err
	}
	p, err := q.SaveAccountCLIProvider(ctx, sqlc.SaveAccountCLIProviderParams{
		ID: req.ProviderId, UserID: user, Name: cmp.Or(strings.TrimSpace(deref(b.Name)), req.ProviderId),
		Args: runtime, RunnerID: runnerID, Models: strings.Join(*b.Models, ","), Now: time.Now().UnixMilli(),
	})
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	h.Changes.PublishFor(user, change.TopicSettings, change.TopicSessions)
	return api.SetProvider200JSONResponse(providerView(settings.Provider{
		ID: p.ID, Name: p.Name, API: p.Api, Args: p.Args, RunnerID: p.RunnerID, Models: *b.Models, ModelCount: len(*b.Models),
	})), nil
}

func (h *handler) accountCLIMCP(w http.ResponseWriter, r *http.Request) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if h.CLIMCP == nil || !strings.HasPrefix(token, cliproc.CLIMCPTokenPrefix) {
		writeError(w, http.StatusForbidden, "account CLI tools require an active turn")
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
	if p.Api != "oar" || !slices.Contains(strings.Split(p.Models, ","), req.Body.ModelID) {
		return errInvalid
	}
	s, err := q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{UserID: user, BotID: req.BotId, SessionID: req.SessionId})
	if err != nil {
		return err
	}
	if s.RunnerID == "" || s.RunnerID != p.RunnerID {
		return account.ErrDenied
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

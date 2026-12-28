package server

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
)

const sessionCookie = "dex_session"

type identityKey struct{}

type requestIdentity struct {
	id, role, defaultBotID string
}

func requester(ctx context.Context) requestIdentity {
	user, _ := ctx.Value(identityKey{}).(requestIdentity)
	return user
}

func requestUserID(ctx context.Context) string { return requester(ctx).id }

const signIn = "sign in with the access token; run `dex token` on the dex host to print it"

func requestToken(r *http.Request) string {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if ok {
		return got
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		return c.Value
	}
	return ""
}

func (h *handler) CreateSession(ctx context.Context, req api.CreateSessionRequestObject) (api.CreateSessionResponseObject, error) {
	if req.Body == nil || h.AccountDB == nil {
		return api.CreateSession401JSONResponse{Error: "the token is not correct"}, nil
	}
	token, err := account.OpenDevice(ctx, sqlc.New(h.AccountDB), req.Body.Token)
	if errors.Is(err, account.ErrDenied) {
		return api.CreateSession401JSONResponse{Error: "the token is not correct"}, nil
	}
	if err != nil {
		return nil, err
	}
	cookie := h.browserCookie(token, 400*24*60*60)
	return api.CreateSession204Response{Headers: api.CreateSession204ResponseHeaders{SetCookie: &cookie}}, nil
}

func (h *handler) DeleteSession(ctx context.Context, _ api.DeleteSessionRequestObject) (api.DeleteSessionResponseObject, error) {
	if token, ok := ctx.Value(accountTokenKey{}).(string); ok && h.AccountDB != nil {
		if err := account.CloseDevice(ctx, sqlc.New(h.AccountDB), token); err != nil {
			return nil, err
		}
	}
	cookie := h.browserCookie("", -1)
	return api.DeleteSession204Response{Headers: api.DeleteSession204ResponseHeaders{SetCookie: &cookie}}, nil
}

func (h *handler) browserCookie(token string, maxAge int) string {
	// No Domain: the browser sends the cookie only to this host.
	//nolint:gosec // G124: no Secure flag, because dex serves plain HTTP; a Secure cookie would never return.
	return (&http.Cookie{Name: sessionCookie, Value: token, Path: "/", MaxAge: maxAge, HttpOnly: true, SameSite: http.SameSiteStrictMode}).String()
}

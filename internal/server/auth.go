package server

import (
	"context"
	"database/sql"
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

// EmbeddedHandler supplies the installation credential on the in-process native
// workspace bridge. Every API request still passes through account authentication.
func EmbeddedHandler(next http.Handler, conn *sql.DB) http.Handler {
	q := sqlc.New(conn)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, cookieErr := r.Cookie(sessionCookie)
		if (strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/claim" || r.URL.Path == mcpStartPath) &&
			r.Header.Get("Authorization") == "" && errors.Is(cookieErr, http.ErrNoCookie) {
			token, err := q.GetAccessToken(r.Context())
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				writeError(w, http.StatusInternalServerError, "could not read the installation credential")
				return
			}
			if token != "" {
				r = r.Clone(r.Context())
				r.Header.Set("Authorization", "Bearer "+token)
			}
		}
		next.ServeHTTP(w, r)
	})
}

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

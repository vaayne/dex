package server

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/cliproc"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

const sessionCookie = "dex_session"

const signIn = "sign in with the access token; run `dex token` on the dex host to print it"

// requireToken lets a request reach the API only with the token, as a Bearer token or as the
// session cookie. The web UI files stay public, so the browser can show the sign-in form.
func requireToken(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bearer, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if r.URL.Path == engine.CLIMCPPath {
			// The MCP handler authenticates every request with its turn grant.
			next.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") && strings.HasPrefix(bearer, cliproc.CLIMCPTokenPrefix) && !authorized(r, token) {
			writeError(w, http.StatusUnauthorized, signIn)
			return
		}
		public := !strings.HasPrefix(r.URL.Path, "/api/") || r.Method == http.MethodPost && r.URL.Path == "/api/session"
		if !public && token != "" && !authorized(r, token) {
			writeError(w, http.StatusUnauthorized, signIn)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func authorized(r *http.Request, token string) bool {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			return false
		}
		got = c.Value
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

func (h *handler) CreateSession(ctx context.Context, req api.CreateSessionRequestObject) (api.CreateSessionResponseObject, error) {
	token := h.Token
	switch {
	case h.AccountDB != nil:
		if req.Body == nil {
			return api.CreateSession401JSONResponse{Error: "the token is not correct"}, nil
		}
		token = req.Body.Token
		if _, err := account.Authenticate(ctx, sqlc.New(h.AccountDB), token); errors.Is(err, account.ErrDenied) {
			return api.CreateSession401JSONResponse{Error: "the token is not correct"}, nil
		} else if err != nil {
			return nil, err
		}
	case token == "":
		return api.CreateSession204Response{}, nil
	case req.Body == nil || subtle.ConstantTimeCompare([]byte(req.Body.Token), []byte(token)) != 1:
		return api.CreateSession401JSONResponse{Error: "the token is not correct"}, nil
	}
	// No Domain: the browser sends the cookie only to this host. The cookie expires when the token
	// changes.
	//nolint:gosec // G124: no Secure flag, because dex serves plain HTTP; a Secure cookie would never return.
	cookie := (&http.Cookie{Name: sessionCookie, Value: token, Path: "/", MaxAge: 400 * 24 * 60 * 60, HttpOnly: true, SameSite: http.SameSiteStrictMode}).String()
	return api.CreateSession204Response{Headers: api.CreateSession204ResponseHeaders{SetCookie: &cookie}}, nil
}

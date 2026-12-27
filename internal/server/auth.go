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

type identityKey struct{}

type requestIdentity struct {
	id, role, defaultBotID string
	enrolled               bool
}

func requester(ctx context.Context) requestIdentity {
	user, _ := ctx.Value(identityKey{}).(requestIdentity)
	return user
}

func requestUserID(ctx context.Context) string { return requester(ctx).id }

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
		public := !strings.HasPrefix(r.URL.Path, "/api/") ||
			r.URL.Path == "/api/session" && (r.Method == http.MethodPost || r.Method == http.MethodDelete)
		if !public {
			if token != "" && !authorized(r, token) {
				writeError(w, http.StatusUnauthorized, signIn)
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), identityKey{}, requestIdentity{id: "owner", role: "admin"}))
		}
		next.ServeHTTP(w, r)
	})
}

func authorized(r *http.Request, token string) bool {
	return subtle.ConstantTimeCompare([]byte(requestToken(r)), []byte(token)) == 1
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
	token := h.Token
	switch {
	case h.AccountDB != nil:
		if req.Body == nil {
			return api.CreateSession401JSONResponse{Error: "the token is not correct"}, nil
		}
		var err error
		token, err = account.OpenDevice(ctx, sqlc.New(h.AccountDB), req.Body.Token)
		if errors.Is(err, account.ErrDenied) {
			return api.CreateSession401JSONResponse{Error: "the token is not correct"}, nil
		}
		if err != nil {
			return nil, err
		}
	case token == "":
		return api.CreateSession204Response{}, nil
	case req.Body == nil || subtle.ConstantTimeCompare([]byte(req.Body.Token), []byte(token)) != 1:
		return api.CreateSession401JSONResponse{Error: "the token is not correct"}, nil
	}
	cookie := h.browserCookie(token, 400*24*60*60)
	return api.CreateSession204Response{Headers: api.CreateSession204ResponseHeaders{SetCookie: &cookie}}, nil
}

func (h *handler) DeleteSession(ctx context.Context, _ api.DeleteSessionRequestObject) (api.DeleteSessionResponseObject, error) {
	if token, ok := ctx.Value(accountTokenKey{}).(string); ok {
		if err := account.CloseDevice(ctx, sqlc.New(h.AccountDB), token); err != nil {
			return nil, err
		}
	}
	cookie := h.browserCookie("", -1)
	return api.DeleteSession204Response{Headers: api.DeleteSession204ResponseHeaders{SetCookie: &cookie}}, nil
}

func (h *handler) browserCookie(token string, maxAge int) string {
	sameSite := http.SameSiteStrictMode
	if h.AccountDB != nil {
		// OAuth returns to an authenticated top-level GET. Unsafe requests still use origin checks.
		sameSite = http.SameSiteLaxMode
	}
	// No Domain: the browser sends the cookie only to this host.
	//nolint:gosec // G124: no Secure flag, because dex serves plain HTTP; a Secure cookie would never return.
	return (&http.Cookie{Name: sessionCookie, Value: token, Path: "/", MaxAge: maxAge, HttpOnly: true, SameSite: sameSite}).String()
}

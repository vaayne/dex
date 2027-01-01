package server

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/cliproc"
	"github.com/vaayne/dex/internal/engine"
)

type verifiedOwnerKey struct{}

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
		if !public && token != "" {
			if !authorized(r, token) {
				writeError(w, http.StatusUnauthorized, signIn)
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), verifiedOwnerKey{}, true))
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

func (h *handler) CreateSession(_ context.Context, req api.CreateSessionRequestObject) (api.CreateSessionResponseObject, error) {
	if h.Token == "" {
		return api.CreateSession204Response{}, nil
	}
	if subtle.ConstantTimeCompare([]byte(req.Body.Token), []byte(h.Token)) != 1 {
		return api.CreateSession401JSONResponse{Error: "the token is not correct"}, nil
	}
	// No Domain: the browser sends the cookie only to this host. The cookie expires when the token
	// changes.
	//nolint:gosec // G124: no Secure flag, because dex serves plain HTTP; a Secure cookie would never return.
	cookie := (&http.Cookie{Name: sessionCookie, Value: h.Token, Path: "/", MaxAge: 400 * 24 * 60 * 60, HttpOnly: true, SameSite: http.SameSiteStrictMode}).String()
	return api.CreateSession204Response{Headers: api.CreateSession204ResponseHeaders{SetCookie: &cookie}}, nil
}

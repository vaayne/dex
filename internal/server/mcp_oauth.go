package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

const (
	mcpStartPath         = "/mcp/oauth/start"
	mcpCallbackPath      = "/mcp/oauth/callback"
	mcpNativeCallbackURL = "dex-workspace:/mcp/oauth/callback"
	mcpOAuthTTL          = 10 * time.Minute
	mcpStartTTL          = 2 * time.Minute
)

type mcpOAuthRequestKey struct{}
type mcpOAuthOrigin struct {
	origin, host string
	credential   [sha256.Size]byte
}

type mcpOAuthRequests struct {
	mu      sync.Mutex
	pending map[string]pendingMCPGrant
}

type pendingMCPGrant struct {
	cancel          context.CancelFunc
	binding         string
	host            string
	botID           string
	user, publicBot string
	credential      [sha256.Size]byte
	secure          bool
	expires         time.Time
	grant           *engine.MCPAuthorization
	native          bool
	startTicket     string
	startExpires    time.Time
	authURL         string
	nonce           string
}

type mcpOAuthStart struct {
	link                    string
	cookie, startURL, nonce *string
}

func (h *handler) StartMcpOAuth(ctx context.Context, req api.StartMcpOAuthRequestObject) (api.StartMcpOAuthResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	native := req.Body.Native != nil && *req.Body.Native
	start, err := h.startMcpOAuth(ctx, botID(ctx), string(req.Body.Scope), req.Name, native)
	if err != nil {
		return nil, err
	}
	out := api.StartMcpOAuth200JSONResponse{}
	out.Body.AuthorizationUrl, out.Body.NativeStartUrl, out.Body.NativeNonce = start.link, start.startURL, start.nonce
	out.Headers.SetCookie = start.cookie
	return out, nil
}

func (h *handler) StartSharedMcpOAuth(ctx context.Context, req api.StartSharedMcpOAuthRequestObject) (api.StartSharedMcpOAuthResponseObject, error) {
	native := req.Body != nil && req.Body.Native != nil && *req.Body.Native
	start, err := h.startMcpOAuth(ctx, "", "dex", req.Name, native)
	if err != nil {
		return nil, err
	}
	out := api.StartSharedMcpOAuth200JSONResponse{}
	out.Body.AuthorizationUrl, out.Body.NativeStartUrl, out.Body.NativeNonce = start.link, start.startURL, start.nonce
	out.Headers.SetCookie = start.cookie
	return out, nil
}

func (h *handler) startMcpOAuth(ctx context.Context, id, scope, name string, native bool) (mcpOAuthStart, error) {
	// Only a same-origin browser can start an attempt. Do not trust forwarded headers.
	request, ok := ctx.Value(mcpOAuthRequestKey{}).(mcpOAuthOrigin)
	if !ok {
		return mcpOAuthStart{}, errInvalid
	}
	origin, err := url.Parse(request.origin)
	if err != nil || origin.Hostname() == "" || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" || !strings.EqualFold(origin.Host, request.host) {
		return mcpOAuthStart{}, fmt.Errorf("%w: start MCP authorization from the Dex web page", errInvalid)
	}
	secure := origin.Scheme == "https"
	loopback := origin.Hostname() == "127.0.0.1" || origin.Hostname() == "::1" || origin.Hostname() == "localhost"
	if !secure && (origin.Scheme != "http" || !loopback) {
		return mcpOAuthStart{}, fmt.Errorf("%w: open Dex over HTTPS or on localhost to authorize MCP", errInvalid)
	}
	state := rand.Text()
	requests := &h.mcpOAuth
	requests.mu.Lock()
	maps.DeleteFunc(requests.pending, func(_ string, p pendingMCPGrant) bool { return time.Now().After(p.expires) })
	if len(requests.pending) >= 128 {
		requests.mu.Unlock()
		return mcpOAuthStart{}, fmt.Errorf("%w: too many pending MCP authorization attempts", errInvalid)
	}
	if requests.pending == nil {
		requests.pending = make(map[string]pendingMCPGrant)
	}
	// Reserve the slot before discovery. It cannot complete until grant is set.
	discoveryCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	requests.pending[state] = pendingMCPGrant{botID: id, expires: time.Now().Add(mcpOAuthTTL), cancel: cancel}
	requests.mu.Unlock()
	link, grant, err := h.integrationEngine(ctx).StartMCPAuthorization(discoveryCtx, id, scope, name, origin.String()+mcpCallbackPath, state)
	requests.mu.Lock()
	defer requests.mu.Unlock()
	if err != nil {
		delete(requests.pending, state)
		return mcpOAuthStart{}, err
	}
	if _, kept := requests.pending[state]; !kept {
		return mcpOAuthStart{}, engine.ErrItemNotFound
	}
	now := time.Now()
	publicBot, _ := ctx.Value(integrationBotKey{}).(string)
	p := pendingMCPGrant{binding: rand.Text(), host: origin.Host, secure: secure, botID: id, expires: now.Add(mcpOAuthTTL), grant: grant, native: native, user: accountID(ctx), publicBot: publicBot, credential: request.credential}
	start := mcpOAuthStart{link: link}
	if native {
		p.startTicket, p.nonce = rand.Text(), rand.Text()
		p.startExpires, p.authURL = now.Add(mcpStartTTL), link
		start.startURL = new(origin.String() + mcpStartPath + "?" + url.Values{"ticket": {p.startTicket}}.Encode())
		start.nonce = &p.nonce
	} else {
		start.cookie = new(mcpOAuthCookie(state, p.binding, p.secure, int(mcpOAuthTTL.Seconds())).String())
	}
	requests.pending[state] = p
	return start, nil
}

func (h *handler) beginNativeMcpOAuth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	query, err := url.ParseQuery(r.URL.RawQuery)
	ticket := query.Get("ticket")
	if err == nil && len(query["ticket"]) == 1 && ticket != "" {
		var caller string
		if h.AccountDB != nil {
			token := requestToken(r)
			if token == "" {
				writeError(w, http.StatusUnauthorized, signIn)
				return
			}
			user, err := account.Authenticate(r.Context(), sqlc.New(h.AccountDB), token)
			if err != nil {
				writeError(w, http.StatusUnauthorized, signIn)
				return
			}
			caller = user.ID
		}
		if state, p, ok := h.mcpOAuth.takeStartTicket(ticket, r.Host, caller); ok {
			err := h.withMCPAccount(r.Context(), p, func(ctx context.Context, bots *engine.Bots) error {
				return bots.CheckMCPAuthorization(ctx, p.grant)
			})
			if err == nil {
				http.SetCookie(w, mcpOAuthCookie(state, p.binding, p.secure, int(mcpOAuthTTL.Seconds())))
				http.Redirect(w, r, p.authURL, http.StatusFound)
				return
			}
		}
	}
	writeError(w, http.StatusBadRequest, "invalid or expired MCP authorization request; start again from Integrations")
}

func (h *handler) withMCPAccount(ctx context.Context, p pendingMCPGrant, run func(context.Context, *engine.Bots) error) error {
	if p.user == "" {
		return nil
	}
	user, err := sqlc.New(h.AccountDB).AuthenticateUser(ctx, p.credential[:])
	if err != nil || user.ID != p.user {
		return account.ErrDenied
	}
	chat, err := h.AccountChat(p.user)
	if err != nil {
		return err
	}
	return chat.WithIntegrations(ctx, p.publicBot, false, func(bots *engine.Bots, runtime string) error {
		if runtime != p.botID {
			return engine.ErrItemNotFound
		}
		return run(ctx, bots)
	})
}

func (requests *mcpOAuthRequests) takeStartTicket(ticket, host, user string) (string, pendingMCPGrant, bool) {
	requests.mu.Lock()
	defer requests.mu.Unlock()
	now := time.Now()
	for state, p := range requests.pending {
		if (p.user == "" || p.user == user) && p.startTicket != "" && subtle.ConstantTimeCompare([]byte(p.startTicket), []byte(ticket)) == 1 {
			// Spend the ticket even if the browser used the wrong origin or arrived too late.
			p.startTicket = ""
			requests.pending[state] = p
			valid := p.native && p.grant != nil && now.Before(p.startExpires) && now.Before(p.expires) && strings.EqualFold(host, p.host)
			return state, p, valid
		}
	}
	return "", pendingMCPGrant{}, false
}

func mcpOAuthCookie(state, value string, secure bool, age int) *http.Cookie {
	//nolint:gosec // HTTPS uses Secure. The only other allowed origin is HTTP on loopback.
	return &http.Cookie{Name: "dex_mcp_oauth_" + state, Value: value, Path: mcpCallbackPath, MaxAge: age, Secure: secure, HttpOnly: true, SameSite: http.SameSiteLaxMode}
}

func (h *handler) finishMcpOAuth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query["state"]) != 1 {
		writeError(w, 400, "invalid MCP authorization state")
		return
	}
	state := query.Get("state")
	cookie, cookieErr := r.Cookie(mcpOAuthCookie(state, "", false, 0).Name)
	token := requestToken(r)
	if h.AccountDB == nil || token == "" && cookieErr != nil {
		writeError(w, http.StatusUnauthorized, signIn)
		return
	}
	q := sqlc.New(h.AccountDB)
	var callerID string
	if token != "" {
		caller, err := account.Authenticate(r.Context(), q, token)
		if err != nil {
			writeError(w, http.StatusUnauthorized, signIn)
			return
		}
		callerID = caller.ID
	}
	requests := &h.mcpOAuth
	requests.mu.Lock()
	p, ok := requests.pending[state]
	valid := ok && p.grant != nil && time.Now().Before(p.expires) &&
		strings.EqualFold(r.Host, p.host) && cookieErr == nil &&
		subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(p.binding)) == 1 &&
		(callerID == "" || callerID == p.user)
	if valid {
		delete(requests.pending, state)
	}
	requests.mu.Unlock()
	if !valid {
		writeError(w, http.StatusBadRequest, "invalid or expired MCP authorization state; start again from Integrations")
		return
	}
	// The callback can carry the OAuth cookie without the Strict session cookie.
	// Verify the credential that started the attempt before using the grant.
	user, err := q.AuthenticateUser(r.Context(), p.credential[:])
	if err != nil || user.ID != p.user {
		writeError(w, http.StatusUnauthorized, signIn)
		return
	}

	http.SetCookie(w, mcpOAuthCookie(state, "", p.secure, -1))
	redirectNative := func(status, message string) {
		values := url.Values{"nonce": {p.nonce}, "status": {status}}
		if message != "" {
			values.Set("error", message)
		}
		http.Redirect(w, r, mcpNativeCallbackURL+"?"+values.Encode(), http.StatusSeeOther)
	}
	fail := func(message string) {
		if p.native {
			redirectNative("error", message)
		} else {
			writeError(w, http.StatusBadRequest, message)
		}
	}
	if query.Has("error") || len(query["code"]) != 1 || len(query["iss"]) > 1 {
		if p.native && query.Get("error") == "access_denied" {
			redirectNative("cancelled", "")
		} else {
			fail("MCP authorization did not complete; return to Integrations and try again")
		}
		return
	}
	var iss *string
	if query.Has("iss") {
		iss = new(query.Get("iss"))
	}
	destination := "/integrations?section=mcp"
	finish := func(ctx context.Context, bots *engine.Bots) error {
		return bots.FinishMCPAuthorization(ctx, p.grant, query.Get("code"), iss)
	}
	if p.user != "" {
		if err := h.withMCPAccount(r.Context(), p, finish); err != nil {
			fail("MCP authorization failed; return to Integrations and try again")
			return
		}
		if p.publicBot != "" {
			destination = "/b/" + url.PathEscape(p.publicBot) + "/integrations"
		}
	} else {
		if p.botID != "" {
			if _, err := h.Bots.Bot(r.Context(), p.botID); err != nil {
				fail("the MCP authorization target is no longer available")
				return
			}
			destination = "/b/" + url.PathEscape(p.botID) + "/integrations"
		}
		if err := finish(r.Context(), h.Engine); err != nil {
			fail("MCP authorization failed; return to Integrations and try again")
			return
		}
	}
	if p.native {
		redirectNative("ok", "")
		return
	}
	http.Redirect(w, r, destination, http.StatusSeeOther)
}

func (requests *mcpOAuthRequests) cancelBot(id string) {
	requests.mu.Lock()
	defer requests.mu.Unlock()
	for state, p := range requests.pending {
		if p.botID == id {
			if p.cancel != nil {
				p.cancel()
			}
			delete(requests.pending, state)
		}
	}
}

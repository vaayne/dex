package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/engine"
)

func TestUserCannotReuseAnExpiredNativeMcpOAuthTicket(t *testing.T) {
	t.Parallel()

	// Given an expired start ticket for a grant that has not expired.
	const state, ticket, host = "state", "ticket", "dex.example"
	now := time.Now()
	h := &handler{mcpOAuth: mcpOAuthRequests{pending: map[string]pendingMCPGrant{
		state: {
			native:       true,
			startTicket:  ticket,
			startExpires: now.Add(-time.Minute),
			expires:      now.Add(time.Minute),
			host:         host,
			binding:      "browser-binding",
			authURL:      "https://provider.example/authorize",
			grant:        new(engine.MCPAuthorization),
		},
	}}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+mcpStartPath, h.beginNativeMcpOAuth)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client := srv.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	checkRejected := func(attempt string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+mcpStartPath+"?ticket="+ticket, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || len(resp.Header.Values("Set-Cookie")) != 0 {
			t.Errorf("%s: got status %d and Set-Cookie %v, want 400 with no Set-Cookie", attempt, resp.StatusCode, resp.Header.Values("Set-Cookie"))
		}
	}

	// When the browser opens the ticket, Dex rejects it without setting a cookie.
	checkRejected("expired ticket")

	// Then Dex rejects the spent ticket even if its deadline is no longer in the past.
	h.mcpOAuth.mu.Lock()
	if pending, ok := h.mcpOAuth.pending[state]; ok {
		pending.startExpires = now.Add(time.Minute)
		h.mcpOAuth.pending[state] = pending
	}
	h.mcpOAuth.mu.Unlock()
	checkRejected("replayed ticket")
}

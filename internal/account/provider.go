package account

import (
	"database/sql"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/publichttp"
)

var providerHTTP = &http.Transport{
	DialContext:         publichttp.DialContext(&net.Dialer{Timeout: 15 * time.Second}),
	TLSHandshakeTimeout: 10 * time.Second,
	IdleConnTimeout:     90 * time.Second,
}

// providerClient supplies PiG's Fetch client. Each retry goes through RoundTrip.
func providerClient(q *sqlc.Queries, user, runtimeID, provider string, base http.RoundTripper) *http.Client {
	return &http.Client{Transport: providerTransport{q: q, user: user, runtimeID: runtimeID, provider: provider, base: base},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type providerTransport struct {
	q                         *sqlc.Queries
	user, runtimeID, provider string
	base                      http.RoundTripper
}

func (t providerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	handedOff := false
	defer func() {
		if !handedOff && req.Body != nil {
			_ = req.Body.Close()
		}
	}()
	p, err := t.q.HTTPAccount(req.Context(), sqlc.HTTPAccountParams{UserID: t.user, RuntimeID: t.runtimeID, ProviderID: t.provider})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrDenied
	}
	if err != nil {
		return nil, err
	}
	path := map[string]string{"openai-completions": "/chat/completions", "openai-responses": "/responses", "anthropic-messages": "/messages"}[p.Api]
	if path == "" || req.Method != http.MethodPost || req.URL.String() != strings.TrimRight(p.BaseUrl, "/")+path || req.URL.User != nil || strings.HasPrefix(p.ApiKey, "op://") {
		return nil, ErrDenied
	}
	out := req.Clone(req.Context())
	out.Host = out.URL.Host
	out.Header.Del("Authorization")
	out.Header.Del("X-Api-Key")
	out.Header.Del("Cookie")
	if p.ApiKey != "" {
		if p.Api == "anthropic-messages" {
			out.Header.Set("X-Api-Key", p.ApiKey)
		} else {
			out.Header.Set("Authorization", "Bearer "+p.ApiKey)
		}
	}
	handedOff = true
	res, err := t.base.RoundTrip(out)
	if res != nil {
		res.Request = req
	}
	return res, err
}

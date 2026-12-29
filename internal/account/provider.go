package account

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/publichttp"
)

var providerHTTP = &http.Transport{
	DialContext:         publichttp.DialContext(&net.Dialer{Timeout: 15 * time.Second}),
	TLSHandshakeTimeout: 10 * time.Second,
	IdleConnTimeout:     90 * time.Second,
}

type providerTransport struct {
	q                      *sqlc.Queries
	user, runtimeID, grant string
	model                  engine.ModelRef
	base                   http.RoundTripper
	primary                *providerTransport
	runner                 runnerGrant
	taskAttention          string
}

// Each provider retry goes through the captured grant in RoundTrip.
func (t providerTransport) client() *http.Client {
	return &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

func (t providerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	handedOff := false
	defer func() {
		if !handedOff && req.Body != nil {
			_ = req.Body.Close()
		}
	}()
	p, err := t.authorize(req.Context())
	if err != nil {
		return nil, err
	}
	enhanced := p.HostNetwork != 0 && (p.DirectoryID != "" || p.Api == "azure-openai" || p.Api == "bedrock-converse-stream" || p.Api == "google-generative-ai")
	var out *http.Request
	if enhanced {
		prefix := strings.TrimRight(p.BaseUrl, "/") + "/"
		if req.Method != http.MethodPost || !strings.HasPrefix(req.URL.String(), prefix) || req.URL.User != nil || strings.HasPrefix(p.ApiKey, "op://") {
			return nil, ErrDenied
		}
		out = req.Clone(req.Context())
		out.Host = out.URL.Host
		out.Header.Del("Cookie")
	} else {
		path := map[string]string{"openai-completions": "/chat/completions", "openai-responses": "/responses", "anthropic-messages": "/messages"}[p.Api]
		if path == "" || req.Method != http.MethodPost || req.URL.String() != strings.TrimRight(p.BaseUrl, "/")+path || req.URL.User != nil || strings.HasPrefix(p.ApiKey, "op://") {
			return nil, ErrDenied
		}
		out = req.Clone(req.Context())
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
	}
	handedOff = true
	base := t.base
	if p.HostNetwork != 0 && base == providerHTTP {
		base = http.DefaultTransport
	}
	res, err := base.RoundTrip(out)
	if res != nil {
		res.Request = req
		if res.Body != nil {
			res.Body = providerBody{ReadCloser: res.Body, ctx: req.Context(), transport: t}
		}
	}
	return res, err
}

func (t providerTransport) authorize(ctx context.Context) (sqlc.HTTPAccountRow, error) {
	if t.taskAttention != "" {
		if _, err := taskAttentionGrant(ctx, t.q, t.user, t.runtimeID, t.taskAttention); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				err = ErrDenied
			}
			return sqlc.HTTPAccountRow{}, err
		}
	}
	if err := t.runner.check(ctx, t.q, t.user); err != nil {
		return sqlc.HTTPAccountRow{}, err
	}
	if t.primary != nil {
		if _, err := t.primary.authorize(ctx); err != nil {
			return sqlc.HTTPAccountRow{}, err
		}
	}
	p, err := t.q.HTTPAccount(ctx, sqlc.HTTPAccountParams{UserID: t.user, RuntimeID: t.runtimeID, ProviderID: t.model.Provider})
	if errors.Is(err, sql.ErrNoRows) || err == nil && (p.GrantVersion+"/"+t.model.ModelID != t.grant ||
		!slices.Contains(strings.Split(p.Models, ","), t.model.ModelID)) {
		return sqlc.HTTPAccountRow{}, ErrDenied
	}
	return p, err
}

type providerBody struct {
	io.ReadCloser
	ctx       context.Context
	transport providerTransport
}

func (b providerBody) Read(buf []byte) (int, error) {
	if _, err := b.transport.authorize(b.ctx); err != nil {
		return 0, err
	}
	n, err := b.ReadCloser.Read(buf)
	if n > 0 {
		if _, denied := b.transport.authorize(b.ctx); denied != nil {
			return 0, denied
		}
	}
	return n, err
}

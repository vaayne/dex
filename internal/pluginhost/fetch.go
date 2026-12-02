package pluginhost

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/recally-io/dex/internal/publichttp"
)

const (
	maxFetchRequest  = 1 << 20
	maxFetchResponse = 2 << 20
	maxFetchHeaders  = 64
)

var (
	errFetchUnavailable = errors.New("dex.fetch is not available in this handler")
	errFetchOrigin      = errors.New("dex.fetch: the URL origin is not approved for this plugin")
	fetchMethods        = []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
)

type fetchRequest struct {
	URL     string
	Method  string
	Headers map[string]string
	Body    *string
}

type fetchResponse struct {
	Status  int                 `json:"status"`
	Headers map[string][]string `json:"headers"`
	Body    string              `json:"body"`
}

// newFetchClient connects only to public addresses and returns redirects to the plugin. A plugin
// can follow a redirect only with a new fetch, which checks the origin again. The transport
// ignores proxy settings, because a proxy would choose the destination address.
func newFetchClient() *http.Client {
	dial := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Client{
		Transport: &http.Transport{
			DialContext:           publichttp.DialContext(dial),
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 20 * time.Second,
			IdleConnTimeout:       90 * time.Second,
			MaxIdleConns:          16,
			ForceAttemptHTTP2:     true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// fetch sends one request to an origin that the Owner approved for the plugin. The call
// deadline of the VM also limits the request.
func fetch(ctx context.Context, client *http.Client, origins []string, a fetchRequest) (fetchResponse, error) {
	if origins == nil {
		return fetchResponse{}, errFetchUnavailable
	}
	u, err := url.Parse(a.URL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || !slices.Contains(origins, origin(u)) {
		return fetchResponse{}, errFetchOrigin
	}
	method := strings.ToUpper(a.Method)
	if method == "" {
		method = http.MethodGet
	}
	if !slices.Contains(fetchMethods, method) || len(a.Headers) > maxFetchHeaders || a.Body != nil && len(*a.Body) > maxFetchRequest {
		return fetchResponse{}, errors.New("dex.fetch: use GET, HEAD, POST, PUT, PATCH, or DELETE, up to 64 headers, and a body up to 1 MiB")
	}
	var body io.Reader
	if a.Body != nil {
		body = strings.NewReader(*a.Body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return fetchResponse{}, err
	}
	for name, value := range a.Headers {
		req.Header.Set(name, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fetchResponse{}, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchResponse+1))
	if err != nil {
		return fetchResponse{}, err
	}
	if len(data) > maxFetchResponse {
		return fetchResponse{}, errors.New("dex.fetch: the response exceeds 2 MiB")
	}
	headers := make(map[string][]string, len(resp.Header))
	for name, values := range resp.Header {
		headers[strings.ToLower(name)] = values
	}
	return fetchResponse{Status: resp.StatusCode, Headers: headers, Body: strings.ToValidUTF8(string(data), "�")}, nil
}

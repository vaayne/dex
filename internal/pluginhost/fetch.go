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

	"github.com/vaayne/dex/internal/publichttp"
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

type fetchTarget struct {
	onAuthorizedRead func(*url.URL)
	url              string
	origin           string
	methods          []string
	credentials      []string
}

type fetchRequest struct {
	Credential string
	URL        string
	Method     string
	Headers    map[string]string
	Body       *string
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
			DialContext:            publichttp.DialContext(dial),
			TLSHandshakeTimeout:    10 * time.Second,
			ResponseHeaderTimeout:  20 * time.Second,
			MaxResponseHeaderBytes: 64 << 10,
			IdleConnTimeout:        90 * time.Second,
			MaxIdleConns:           16,
			ForceAttemptHTTP2:      true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// fetch sends one request to an origin that the Owner approved for the plugin. The call
// deadline of the VM also limits the request.
func fetch(ctx context.Context, client *http.Client, info callInfo, a fetchRequest) (fetchResponse, error) {
	if info.targets == nil {
		return fetchResponse{}, errFetchUnavailable
	}
	u, err := url.Parse(a.URL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Fragment != "" || u.Opaque != "" {
		return fetchResponse{}, errFetchOrigin
	}
	targetIndex := slices.IndexFunc(info.targets, func(target fetchTarget) bool {
		return target.origin == origin(u) && (target.url == "" || target.url == a.URL)
	})
	if targetIndex < 0 {
		return fetchResponse{}, errFetchOrigin
	}
	target := info.targets[targetIndex]
	method := strings.ToUpper(a.Method)
	if method == "" {
		method = http.MethodGet
	}
	if !slices.Contains(target.methods, method) {
		return fetchResponse{}, errors.New("dex.fetch: the method is not approved for this origin")
	}
	if len(a.Headers) > maxFetchHeaders || a.Body != nil && len(*a.Body) > maxFetchRequest {
		return fetchResponse{}, errors.New("dex.fetch: use up to 64 headers and a body up to 1 MiB")
	}
	var body io.Reader
	if a.Body != nil {
		body = strings.NewReader(*a.Body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return fetchResponse{}, errors.New("dex.fetch: invalid request")
	}
	for name, value := range a.Headers {
		if sensitiveHeader(name) || strings.EqualFold(name, "Host") {
			return fetchResponse{}, errors.New("dex.fetch: authentication and Host headers are reserved")
		}
		req.Header.Set(name, value)
	}
	if a.Credential != "" {
		secret := info.credentials[a.Credential]
		if secret == "" || strings.TrimSpace(secret) != secret || !slices.Contains(target.credentials, a.Credential) {
			return fetchResponse{}, errors.New("dex.fetch: the credential is not available for this origin")
		}
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	// Copy the client so even an injected test transport cannot follow redirects or use cookies.
	requestClient := *client
	requestClient.Jar = nil
	requestClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := requestClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return fetchResponse{}, ctx.Err()
		}
		return fetchResponse{}, errors.New("dex.fetch: upstream request failed")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchResponse+1))
	if err != nil {
		return fetchResponse{}, errors.New("dex.fetch: cannot read the upstream response")
	}
	if len(data) > maxFetchResponse {
		return fetchResponse{}, errors.New("dex.fetch: the response exceeds 2 MiB")
	}
	headers := make(map[string][]string, len(resp.Header))
	for name, values := range resp.Header {
		if sensitiveHeader(name) || info.redact(name) != name {
			continue
		}
		clean := make([]string, len(values))
		for i, value := range values {
			clean[i] = info.redact(strings.ToValidUTF8(value, "�"))
		}
		headers[strings.ToLower(name)] = clean
	}
	responseBody := info.redact(strings.ToValidUTF8(string(data), "�"))
	if info.containsCredential(responseBody) {
		return fetchResponse{}, errors.New("dex.fetch: the upstream response contains a credential")
	}
	if target.onAuthorizedRead != nil && method == http.MethodGet && a.Credential != "" && resp.StatusCode == http.StatusOK {
		target.onAuthorizedRead(u)
	}
	return fetchResponse{Status: resp.StatusCode, Headers: headers, Body: responseBody}, nil
}

func sensitiveHeader(name string) bool {
	switch strings.ToLower(name) {
	case "authorization", "proxy-authorization", "proxy-authenticate", "www-authenticate", "authentication-info",
		"proxy-authentication-info", "cookie", "set-cookie", "x-api-key":
		return true
	default:
		return false
	}
}

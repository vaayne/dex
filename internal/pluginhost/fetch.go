package pluginhost

import (
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"html"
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
	maxFetchRequest     = 1 << 20
	maxFetchResponse    = 2 << 20
	maxFetchHeaders     = 64
	maxFetchHeaderBytes = 64 << 10
	maxFetchTimeout     = 30 * time.Second
	maxFetchRedirects   = 5
)

var (
	errFetchUnavailable = errors.New("dex.fetch is not available in this handler")
	errFetchOrigin      = errors.New("dex.fetch: the URL origin is not approved for this plugin")
	fetchMethods        = []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
)

type fetchTarget struct {
	onAuthorizedRead    func(*url.URL)
	url                 string
	origin              string
	methods             []string
	credentials         []string
	allowPrivateNetwork bool
}

type fetchRequest struct {
	Credential      string            `json:"credential"`
	Auth            *fetchAuth        `json:"auth"`
	URL             string            `json:"url"`
	Method          string            `json:"method"`
	Headers         map[string]string `json:"headers"`
	Body            *string           `json:"body"`
	JSON            jsontext.Value    `json:"json"`
	Form            map[string]string `json:"form"`
	BodyBase64      *string           `json:"bodyBase64"`
	TimeoutMS       int               `json:"timeoutMs"`
	FollowRedirects bool              `json:"followRedirects"`
}

type fetchAuth struct {
	Type       string `json:"type"`
	Credential string `json:"credential"`
	Name       string `json:"name"`
	Username   string `json:"username"`
}

type fetchResponse struct {
	Status  int                 `json:"status"`
	Headers map[string][]string `json:"headers"`
	Body    string              `json:"body"`
}

type fetchNetworkKey struct{}

type fetchTransport struct {
	public  *http.Transport
	private *http.Transport
}

func (t fetchTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if allowed, _ := req.Context().Value(fetchNetworkKey{}).(bool); allowed {
		return t.private.RoundTrip(req)
	}
	return t.public.RoundTrip(req)
}

func (t fetchTransport) CloseIdleConnections() {
	t.public.CloseIdleConnections()
	t.private.CloseIdleConnections()
}

func newFetchClient() *http.Client {
	dial := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	public := &http.Transport{
		DialContext:            publichttp.DialContext(dial),
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  20 * time.Second,
		MaxResponseHeaderBytes: maxFetchHeaderBytes,
		IdleConnTimeout:        90 * time.Second,
		MaxIdleConns:           16,
		ForceAttemptHTTP2:      true,
	}
	// Separate pools prevent a public-only request from reusing a private connection.
	private := public.Clone()
	private.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		err = publichttp.ErrNotPublic
		for _, ip := range ips {
			ip = ip.Unmap()
			if !publichttp.IsPublic(ip) && !ip.IsPrivate() && !ip.IsLoopback() {
				continue
			}
			conn, dialErr := dial.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			err = dialErr
		}
		return nil, err
	}
	return &http.Client{Transport: fetchTransport{public: public, private: private}}
}

func fetch(ctx context.Context, client *http.Client, info callInfo, a fetchRequest) (fetchResponse, error) {
	if info.targets == nil {
		return fetchResponse{}, errFetchUnavailable
	}
	if a.TimeoutMS < 0 || a.TimeoutMS > int(maxFetchTimeout/time.Millisecond) {
		return fetchResponse{}, errors.New("dex.fetch: timeoutMs must be between 0 and 30000")
	}
	timeout := maxFetchTimeout
	if a.TimeoutMS > 0 {
		timeout = time.Duration(a.TimeoutMS) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	u, err := url.Parse(a.URL)
	if err != nil {
		return fetchResponse{}, errFetchOrigin
	}
	method := strings.ToUpper(a.Method)
	if method == "" {
		method = http.MethodGet
	}
	body, contentType, err := a.requestBody()
	if err != nil {
		return fetchResponse{}, err
	}
	headers, err := a.requestHeaders(contentType)
	if err != nil {
		return fetchResponse{}, err
	}
	auth := a.Auth
	if a.Credential != "" {
		if auth != nil {
			return fetchResponse{}, errors.New("dex.fetch: use either credential or auth")
		}
		auth = &fetchAuth{Type: "bearer", Credential: a.Credential}
	}
	// The host follows each hop itself so the client never copies headers, cookies, or body.
	requestClient := *client
	requestClient.Jar = nil
	requestClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var filter fetchFilter
	for hop := 0; ; hop++ {
		target, err := approvedFetchTarget(info.targets, u, method)
		if err != nil {
			return fetchResponse{}, err
		}
		req, err := http.NewRequestWithContext(context.WithValue(ctx, fetchNetworkKey{}, target.allowPrivateNetwork), method, u.String(), strings.NewReader(body))
		if err != nil {
			return fetchResponse{}, errors.New("dex.fetch: invalid request")
		}
		req.Header = headers.Clone()
		wireCredential, err := auth.apply(req, target, info)
		if err != nil {
			return fetchResponse{}, err
		}
		if hop == 0 {
			filter = newFetchFilter(info, wireCredential)
		}
		if len(req.URL.String())+fetchHeaderSize(req.Header) > maxFetchHeaderBytes {
			return fetchResponse{}, errors.New("dex.fetch: the URL and headers exceed 64 KiB")
		}
		resp, err := requestClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return fetchResponse{}, ctx.Err()
			}
			return fetchResponse{}, errors.New("dex.fetch: upstream request failed")
		}
		location := resp.Header.Get("Location")
		if !a.FollowRedirects || location == "" || !fetchRedirectStatus(resp.StatusCode) {
			result, err := readFetchResponse(resp, filter)
			if ctx.Err() != nil {
				return fetchResponse{}, ctx.Err()
			}
			if err == nil && target.onAuthorizedRead != nil && method == http.MethodGet && auth != nil && resp.StatusCode == http.StatusOK {
				target.onAuthorizedRead(u)
			}
			return result, err
		}
		_ = resp.Body.Close()
		if hop == maxFetchRedirects {
			return fetchResponse{}, errors.New("dex.fetch: too many redirects")
		}
		// Resolve against the URL before credential injection.
		next, err := u.Parse(location)
		if err != nil || filter.clean(location) != location || filter.clean(next.String()) != next.String() {
			return fetchResponse{}, errors.New("dex.fetch: invalid redirect location")
		}
		if u.Scheme == "https" && next.Scheme == "http" {
			return fetchResponse{}, errFetchOrigin
		}
		if fetchOrigin(u) != fetchOrigin(next) {
			auth, body, headers = nil, "", nil
		}
		if resp.StatusCode != http.StatusTemporaryRedirect && resp.StatusCode != http.StatusPermanentRedirect {
			if method != http.MethodHead {
				method = http.MethodGet
			}
			body = ""
			headers.Del("Content-Type")
		}
		u = next
	}
}

func fetchOrigin(u *url.URL) string {
	if u.Scheme == "http" {
		return "http://" + strings.ToLower(u.Host)
	}
	return origin(u)
}

func approvedFetchTarget(targets []fetchTarget, u *url.URL, method string) (fetchTarget, error) {
	if (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Hostname() == "" || u.Fragment != "" || u.Opaque != "" {
		return fetchTarget{}, errFetchOrigin
	}
	for _, target := range targets {
		if target.origin != fetchOrigin(u) || target.url != "" && target.url != u.String() || u.Scheme == "http" && !target.allowPrivateNetwork {
			continue
		}
		if !slices.Contains(target.methods, method) {
			return fetchTarget{}, errors.New("dex.fetch: the method is not approved for this origin")
		}
		return target, nil
	}
	return fetchTarget{}, errFetchOrigin
}

func (a fetchRequest) requestBody() (string, string, error) {
	var count int
	for _, present := range []bool{a.Body != nil, a.JSON != nil, a.Form != nil, a.BodyBase64 != nil} {
		if present {
			count++
		}
	}
	if count > 1 {
		return "", "", errors.New("dex.fetch: use only one body format")
	}
	var body, contentType string
	switch {
	case a.Body != nil:
		body, contentType = *a.Body, "text/plain; charset=utf-8"
	case a.JSON != nil:
		body, contentType = string(a.JSON), "application/json"
	case a.Form != nil:
		form := make(url.Values, len(a.Form))
		for k, v := range a.Form {
			form.Set(k, v)
		}
		body, contentType = form.Encode(), "application/x-www-form-urlencoded"
	case a.BodyBase64 != nil:
		if len(*a.BodyBase64) > base64.StdEncoding.EncodedLen(maxFetchRequest) {
			return "", "", errors.New("dex.fetch: the request body exceeds 1 MiB")
		}
		data, err := base64.StdEncoding.Strict().DecodeString(*a.BodyBase64)
		if err != nil {
			return "", "", errors.New("dex.fetch: invalid bodyBase64")
		}
		body, contentType = string(data), "application/octet-stream"
	}
	if len(body) > maxFetchRequest {
		return "", "", errors.New("dex.fetch: the request body exceeds 1 MiB")
	}
	return body, contentType, nil
}

func (a fetchRequest) requestHeaders(contentType string) (http.Header, error) {
	if len(a.Headers) > maxFetchHeaders {
		return nil, errors.New("dex.fetch: use up to 64 headers")
	}
	headers := make(http.Header, len(a.Headers)+1)
	for name, value := range a.Headers {
		if sensitiveHeader(name) || reservedFetchHeader(name) {
			return nil, errors.New("dex.fetch: authentication and request framing headers are reserved")
		}
		headers.Set(name, value)
	}
	if contentType != "" && headers.Get("Content-Type") == "" {
		headers.Set("Content-Type", contentType)
	}
	return headers, nil
}

func fetchHeaderSize(headers http.Header) int {
	var size int
	for key, values := range headers {
		for _, value := range values {
			size += len(key) + len(value) + 4
		}
	}
	return size
}

func reservedFetchHeader(name string) bool {
	switch strings.ToLower(name) {
	case "host", "content-length", "connection", "transfer-encoding", "upgrade", "trailer", "te", "keep-alive", "proxy-connection", "accept-encoding":
		return true
	default:
		return false
	}
}

func (a *fetchAuth) apply(req *http.Request, target fetchTarget, info callInfo) (string, error) {
	if a == nil {
		return "", nil
	}
	secret := info.credentials[a.Credential]
	if secret == "" || !slices.Contains(target.credentials, a.Credential) {
		return "", errors.New("dex.fetch: the credential is not available for this origin")
	}
	switch a.Type {
	case "bearer":
		if strings.TrimSpace(secret) == secret && !strings.ContainsAny(secret, "\r\n") {
			req.Header.Set("Authorization", "Bearer "+secret)
			return "", nil
		}
	case "header":
		// A custom credential can own its header, except for protocol control headers.
		if a.Name != "" && (!sensitiveHeader(a.Name) || strings.EqualFold(a.Name, "X-API-Key")) &&
			!reservedFetchHeader(a.Name) && strings.TrimSpace(secret) == secret && !strings.ContainsAny(secret, "\r\n") {
			req.Header.Set(a.Name, secret)
			return "", nil
		}
	case "basic":
		if !strings.Contains(a.Username, ":") {
			req.SetBasicAuth(a.Username, secret)
			encoded, _ := strings.CutPrefix(req.Header.Get("Authorization"), "Basic ")
			return encoded, nil
		}
	case "query":
		if a.Name != "" {
			query, err := url.ParseQuery(req.URL.RawQuery)
			if err != nil {
				return "", errors.New("dex.fetch: invalid credential query")
			}
			query.Set(a.Name, secret)
			req.URL.RawQuery = query.Encode()
			return "", nil
		}
	}
	return "", errors.New("dex.fetch: invalid credential options")
}

func fetchRedirectStatus(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

type fetchFilter struct {
	info callInfo
}

func newFetchFilter(info callInfo, wireCredential string) fetchFilter {
	var values []string
	for _, secret := range info.credentials {
		if secret != "" {
			values = append(values, secret, url.QueryEscape(secret), url.PathEscape(secret), html.EscapeString(secret),
				base64.StdEncoding.EncodeToString([]byte(secret)))
		}
	}
	if wireCredential != "" {
		raw := strings.TrimRight(wireCredential, "=")
		values = append(values, wireCredential, raw, strings.NewReplacer("+", "-", "/", "_").Replace(raw))
	}
	for _, value := range values {
		if encoded, err := json.Marshal(value); err == nil && string(encoded[1:len(encoded)-1]) != value {
			values = append(values, string(encoded[1:len(encoded)-1]))
		}
	}
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	var pairs []string
	for _, value := range values {
		pairs = append(pairs, value, "[secret]")
	}
	info.redactor = strings.NewReplacer(pairs...)
	return fetchFilter{info: info}
}

func (f fetchFilter) clean(value string) string {
	clean := strings.ToValidUTF8(f.info.redact(value), "�")
	if len(f.info.credentials) == 0 {
		return clean
	}
	if f.info.containsCredential(clean) {
		return "[secret]"
	}
	for _, decode := range []func(string) (string, error){url.QueryUnescape, url.PathUnescape} {
		if decoded, err := decode(clean); err == nil && decoded != clean && f.info.containsCredential(decoded) {
			return "[secret]"
		}
	}
	if decoded := html.UnescapeString(clean); decoded != clean && f.info.containsCredential(decoded) {
		return "[secret]"
	}
	return clean
}

func readFetchResponse(resp *http.Response, filter fetchFilter) (fetchResponse, error) {
	defer resp.Body.Close()
	for _, encoding := range resp.Header.Values("Content-Encoding") {
		if !strings.EqualFold(encoding, "identity") {
			return fetchResponse{}, errors.New("dex.fetch: unsupported response content encoding")
		}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchResponse+1))
	if err != nil {
		return fetchResponse{}, errors.New("dex.fetch: cannot read the upstream response")
	}
	if len(data) > maxFetchResponse {
		return fetchResponse{}, errors.New("dex.fetch: the response exceeds 2 MiB")
	}
	headers := make(map[string][]string, len(resp.Header))
	for name, values := range resp.Header {
		if sensitiveHeader(name) || filter.clean(name) != name {
			continue
		}
		clean := make([]string, len(values))
		for i, value := range values {
			clean[i] = filter.clean(value)
		}
		headers[strings.ToLower(name)] = clean
	}
	body := filter.clean(string(data))
	if len(body) > maxFetchResponse {
		return fetchResponse{}, errors.New("dex.fetch: the response exceeds 2 MiB")
	}
	return fetchResponse{Status: resp.StatusCode, Headers: headers, Body: body}, nil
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

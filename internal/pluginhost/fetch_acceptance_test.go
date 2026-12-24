package pluginhost

import (
	"context"
	"encoding/base64"
	json "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestUserFetchFiltersEncodedCredentials(t *testing.T) {
	t.Parallel()
	// Given an upstream that reflects an approved credential in URL encoding.
	const secret = "demo+token/with&symbols"
	encoded := url.QueryEscape(secret)
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+secret {
			t.Error("upstream did not receive the credential")
		}
		w.Header().Set("X-Reflected", encoded)
		_, _ = io.WriteString(w, encoded)
	}))
	t.Cleanup(upstream.Close)
	info := newCallInfo("test", map[string]string{"token": secret}, []fetchTarget{
		{origin: upstream.URL, methods: []string{http.MethodGet}, credentials: []string{"token"}},
	})

	// When the plugin fetches the resource, it receives a filtered response.
	got, err := fetch(t.Context(), upstream.Client(), info, fetchRequest{URL: upstream.URL, Credential: "token"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.Body, encoded) || strings.Contains(strings.Join(got.Headers["x-reflected"], ""), encoded) {
		t.Fatal("fetch exposed the URL-encoded credential")
	}
}

func TestUserFetchKeepsTheDefaultRedirectResponse(t *testing.T) {
	t.Parallel()
	// Given an approved resource that redirects to another path.
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/start" {
			t.Error("fetch followed a redirect without opt-in")
		}
		w.Header().Set("Location", "/next")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	t.Cleanup(upstream.Close)
	info := newCallInfo("test", nil, []fetchTarget{{origin: upstream.URL, methods: []string{http.MethodGet}}})

	// When the request uses the defaults, the plugin receives the redirect.
	got, err := fetch(t.Context(), upstream.Client(), info, fetchRequest{URL: upstream.URL + "/start"})
	if err != nil || got.Status != http.StatusTemporaryRedirect {
		t.Fatalf("fetch returned status %d, error %v", got.Status, err)
	}
}

func TestUserFetchSendsBinaryBody(t *testing.T) {
	t.Parallel()
	// Given a resource that accepts binary uploads.
	payload := []byte{0, 0xff, 1}
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if string(data) != string(payload) || err != nil {
			t.Error("upstream did not receive the binary payload")
		}
		if r.Header.Get("Content-Type") != "application/octet-stream" {
			t.Error("binary upload is missing its content type")
		}
	}))
	t.Cleanup(upstream.Close)
	info := newCallInfo("test", nil, []fetchTarget{{origin: upstream.URL, methods: []string{http.MethodPost}}})

	// When a plugin passes a Base64 body, the upstream receives its bytes.
	var request fetchRequest
	if err := json.Unmarshal([]byte(`{"bodyBase64":"`+base64.StdEncoding.EncodeToString(payload)+`"}`), &request); err != nil {
		t.Fatal(err)
	}
	request.URL = upstream.URL
	request.Method = http.MethodPost
	if _, err := fetch(t.Context(), upstream.Client(), info, request); err != nil {
		t.Fatal(err)
	}
}

func TestUserFetchInjectsCredentialsWithoutReturningThem(t *testing.T) {
	t.Parallel()
	const secret = "demo+key/with&symbols"
	const basicUser = "owner"
	basicValue := base64.StdEncoding.EncodeToString([]byte(basicUser + ":" + secret))
	for _, tc := range []struct {
		name string
		auth fetchAuth
		want string
		read func(*http.Request) string
	}{
		{"bearer", fetchAuth{Type: "bearer", Credential: "key"}, "Bearer " + secret, func(r *http.Request) string { return r.Header.Get("Authorization") }},
		{"basic", fetchAuth{Type: "basic", Credential: "key", Username: basicUser}, "Basic " + basicValue, func(r *http.Request) string { return r.Header.Get("Authorization") }},
		{"custom header", fetchAuth{Type: "header", Credential: "key", Name: "X-API-Key"}, secret, func(r *http.Request) string { return r.Header.Get("X-API-Key") }},
		{"query", fetchAuth{Type: "query", Credential: "key", Name: "api_key"}, secret, func(r *http.Request) string { return r.URL.Query().Get("api_key") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given an upstream that echoes credentials in response data.
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.read(r) != tc.want {
					t.Error("upstream did not receive the approved credential")
				}
				w.Header().Set("X-Reflect", url.QueryEscape(tc.want))
				_, _ = io.WriteString(w, tc.want+" "+url.QueryEscape(tc.want))
			}))
			t.Cleanup(upstream.Close)
			info := newCallInfo("test", map[string]string{"key": secret}, []fetchTarget{
				{origin: upstream.URL, methods: []string{http.MethodGet}, credentials: []string{"key"}},
			})

			// When the plugin fetches the resource, the response exposes no credential.
			got, err := fetch(t.Context(), upstream.Client(), info, fetchRequest{URL: upstream.URL + "?api_key=old", Auth: &tc.auth})
			if err != nil {
				t.Fatal(err)
			}
			for _, value := range []string{secret, url.QueryEscape(secret), basicValue, url.QueryEscape(basicValue)} {
				if strings.Contains(got.Body, value) || strings.Contains(strings.Join(got.Headers["x-reflect"], ""), value) {
					t.Fatal("fetch returned a credential")
				}
			}
		})
	}
}

func TestUserFetchChecksRedirectGrantsAndDropsCrossOriginPayload(t *testing.T) {
	t.Parallel()
	const secret = "approved-token"
	const body = "private request data"
	// Given a redirect to a second origin.
	destination := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || len(data) != 0 || err != nil || len(r.URL.Query()) != 0 ||
			r.Header.Get("Authorization") != "" || r.Header.Get("X-Private") != "" || r.Header.Get("Referer") != "" {
			t.Error("redirect forwarded request data across origins")
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(destination.Close)
	first := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") != secret {
			t.Error("approved origin did not receive its credential")
		}
		location := destination.URL
		if r.URL.Path == "/reflect" {
			location += "?token=" + url.QueryEscape(secret)
		}
		w.Header().Set("Location", location)
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	t.Cleanup(first.Close)
	target := fetchTarget{origin: first.URL, methods: []string{http.MethodPost}, credentials: []string{"token"}}
	req := fetchRequest{URL: first.URL, Method: http.MethodPost, Body: new(body), FollowRedirects: true,
		Headers: map[string]string{"X-Private": "private header"},
		Auth:    &fetchAuth{Type: "query", Credential: "token", Name: "token"}}
	credential := map[string]string{"token": secret}

	// When the plugin follows a redirect, the host requires the actual destination method and origin.
	_, err := fetch(t.Context(), first.Client(), newCallInfo("test", credential, []fetchTarget{target}), req)
	if !errors.Is(err, errFetchOrigin) {
		t.Fatalf("want an origin rejection, got %v", err)
	}
	secondTarget := fetchTarget{origin: destination.URL, methods: []string{http.MethodGet}}
	_, err = fetch(t.Context(), first.Client(), newCallInfo("test", credential, []fetchTarget{target, secondTarget}), req)
	if err == nil || !strings.Contains(err.Error(), "method is not approved") {
		t.Fatalf("want a method rejection, got %v", err)
	}

	// With the destination also approved, only the method is carried across origins.
	secondTarget.methods = []string{http.MethodPost}
	info := newCallInfo("test", credential, []fetchTarget{target, secondTarget})
	got, err := fetch(t.Context(), first.Client(), info, req)
	if err != nil || got.Status != http.StatusAccepted {
		t.Fatalf("redirect returned status %d, error %v", got.Status, err)
	}
	req.URL += "/reflect"
	if _, err := fetch(t.Context(), first.Client(), info, req); err == nil || !strings.Contains(err.Error(), "invalid redirect location") {
		t.Fatalf("want a reflected credential rejection, got %v", err)
	}
}

func TestUserFetchRequiresPrivateNetworkGrantOnEveryHop(t *testing.T) {
	t.Parallel()
	// Given two local origins, a private-network grant applies to one origin only.
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(destination.Close)
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", destination.URL)
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(first.Close)
	// Use a hostname to cover DNS resolution as well as approved literal loopback.
	firstURL := strings.Replace(first.URL, "127.0.0.1", "localhost", 1)
	client := newFetchClient()
	t.Cleanup(client.CloseIdleConnections)
	req := fetchRequest{URL: firstURL, FollowRedirects: true}
	targets := []fetchTarget{
		{origin: firstURL, methods: []string{http.MethodGet}, allowPrivateNetwork: true},
		{origin: destination.URL, methods: []string{http.MethodGet}},
	}

	// The production transport only reaches the second origin after a separate grant.
	if _, err := fetch(t.Context(), client, newCallInfo("test", nil, targets), req); !errors.Is(err, errFetchOrigin) {
		t.Fatalf("want private destination rejection, got %v", err)
	}
	targets[1].allowPrivateNetwork = true
	got, err := fetch(t.Context(), client, newCallInfo("test", nil, targets), req)
	if err != nil || got.Status != http.StatusAccepted {
		t.Fatalf("approved private redirect returned status %d, error %v", got.Status, err)
	}
}

func TestUserFetchUsesBodyTypesAndRejectsOversizeData(t *testing.T) {
	t.Parallel()
	// Given an upstream that accepts a request body and echoes its media type.
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/large" {
			_, _ = io.WriteString(w, strings.Repeat("x", maxFetchResponse+1))
			return
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", r.Header.Get("Content-Type"))
		w.Header().Set("X-Method", r.Method)
		_, _ = w.Write(data)
	}))
	t.Cleanup(upstream.Close)
	info := newCallInfo("test", nil, []fetchTarget{{origin: upstream.URL, methods: []string{
		http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete,
	}}})

	// The requested method and body format are used for each request.
	for _, tc := range []struct {
		method, input, body, contentType string
	}{
		{http.MethodPut, `"json":{"hello":"world"}`, `{"hello":"world"}`, "application/json"},
		{http.MethodPatch, `"form":{"name":"A+B C"}`, "name=A%2BB+C", "application/x-www-form-urlencoded"},
		{http.MethodDelete, `"body":"hello"`, "hello", "text/plain; charset=utf-8"},
	} {
		var req fetchRequest
		if err := json.Unmarshal([]byte("{"+tc.input+"}"), &req); err != nil {
			t.Fatal(err)
		}
		req.URL, req.Method = upstream.URL, tc.method
		got, err := fetch(t.Context(), upstream.Client(), info, req)
		if err != nil || got.Body != tc.body || strings.Join(got.Headers["content-type"], "") != tc.contentType ||
			strings.Join(got.Headers["x-method"], "") != tc.method {
			t.Fatalf("%s returned body %q, headers %v, error %v", tc.method, got.Body, got.Headers, err)
		}
	}

	// Oversize responses and requests both fail at the host boundary.
	if _, err := fetch(t.Context(), upstream.Client(), info, fetchRequest{URL: upstream.URL + "/large"}); err == nil || !strings.Contains(err.Error(), "response exceeds 2 MiB") {
		t.Fatalf("want response size rejection, got %v", err)
	}
	if _, err := fetch(t.Context(), upstream.Client(), info, fetchRequest{
		URL: upstream.URL, Method: http.MethodPut, Body: new(strings.Repeat("x", maxFetchRequest+1)),
	}); err == nil || !strings.Contains(err.Error(), "request body exceeds 1 MiB") {
		t.Fatalf("want request size rejection, got %v", err)
	}
}

func TestUserFetchTimesOutWhileReadingResponse(t *testing.T) {
	t.Parallel()
	// Given a response that sends headers but does not finish until cancellation.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
			return
		}
		<-r.Context().Done()
	}))
	t.Cleanup(upstream.Close)
	client := newFetchClient()
	t.Cleanup(client.CloseIdleConnections)
	info := newCallInfo("test", nil, []fetchTarget{
		{origin: upstream.URL, methods: []string{http.MethodGet}, allowPrivateNetwork: true},
	})

	// When the request budget expires, the plugin receives a deadline error.
	_, err := fetch(t.Context(), client, info, fetchRequest{URL: upstream.URL, TimeoutMS: 200})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want deadline exceeded, got %v", err)
	}
}

func TestUserFetchCannotReachLocalTLSWithoutPrivateNetworkGrant(t *testing.T) {
	t.Parallel()
	// Given a local TLS server with a certificate trusted by the host.
	var requests atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(upstream.Close)
	client := newFetchClient()
	t.Cleanup(client.CloseIdleConnections)
	trusted := upstream.Client().Transport.(*http.Transport).TLSClientConfig
	transports := client.Transport.(fetchTransport)
	transports.private.TLSClientConfig = trusted.Clone()
	transports.public.TLSClientConfig = trusted.Clone()
	target := fetchTarget{origin: upstream.URL, methods: []string{http.MethodGet}, allowPrivateNetwork: true}
	req := fetchRequest{URL: upstream.URL}
	got, err := fetch(t.Context(), client, newCallInfo("test", nil, []fetchTarget{target}), req)
	if err != nil || got.Status != http.StatusAccepted {
		t.Fatalf("approved private TLS returned status %d, error %v", got.Status, err)
	}

	// After the grant is removed, an approved origin alone cannot use the private connection.
	target.allowPrivateNetwork = false
	_, err = fetch(t.Context(), client, newCallInfo("test", nil, []fetchTarget{target}), req)
	if err == nil || requests.Load() != 1 {
		t.Fatalf("private request was not blocked, requests %d, error %v", requests.Load(), err)
	}
}

func TestUserFetchFollowsSameOriginRedirectWithApprovedCredentials(t *testing.T) {
	t.Parallel()
	const token = "local-test-token"
	// Given a same-origin redirect that changes the method and another that loops.
	var loops atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("same-origin request lost its approved credential")
		}
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/next", http.StatusSeeOther)
		case "/next":
			data, err := io.ReadAll(r.Body)
			if err != nil || r.Method != http.MethodGet || len(data) != 0 || r.Header.Get("Content-Type") != "" {
				t.Error("303 redirect did not use GET without the original body")
			}
			w.WriteHeader(http.StatusAccepted)
		case "/loop":
			loops.Add(1)
			http.Redirect(w, r, "/loop", http.StatusTemporaryRedirect)
		}
	}))
	t.Cleanup(upstream.Close)
	info := newCallInfo("test", map[string]string{"token": token}, []fetchTarget{{
		origin: upstream.URL, methods: []string{http.MethodPost, http.MethodGet}, credentials: []string{"token"},
	}})
	req := fetchRequest{URL: upstream.URL + "/start", Method: http.MethodPost, Body: new("payload"),
		Credential: "token", FollowRedirects: true}

	// An approved redirect completes, and a loop ends at the hop limit.
	got, err := fetch(t.Context(), upstream.Client(), info, req)
	if err != nil || got.Status != http.StatusAccepted {
		t.Fatalf("same-origin redirect returned status %d, error %v", got.Status, err)
	}
	req.URL = upstream.URL + "/loop"
	if _, err := fetch(t.Context(), upstream.Client(), info, req); err == nil ||
		!strings.Contains(err.Error(), "too many redirects") || loops.Load() != 6 {
		t.Fatalf("want five redirects, got %d loop requests and error %v", loops.Load(), err)
	}
}

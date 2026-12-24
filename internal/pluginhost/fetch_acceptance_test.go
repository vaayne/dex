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

func TestUserFetchNeverFollowsRedirects(t *testing.T) {
	t.Parallel()
	// Given an allowlisted server that redirects to another path on the same origin.
	var requests atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/next", http.StatusTemporaryRedirect)
		}
	}))
	t.Cleanup(upstream.Close)
	info := newCallInfo("test", nil, []fetchTarget{{origin: upstream.URL, methods: []string{http.MethodGet}}})

	// Legacy request options cannot make the host follow the redirect.
	var req fetchRequest
	if err := json.Unmarshal([]byte(`{"followRedirects":true}`), &req); err != nil {
		t.Fatal(err)
	}
	req.URL = upstream.URL + "/start"
	got, err := fetch(t.Context(), upstream.Client(), info, req)
	if err != nil || got.Status != http.StatusTemporaryRedirect || requests.Load() != 1 {
		t.Fatalf("fetch returned status %d, requests %d, error %v", got.Status, requests.Load(), err)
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
				w.Header().Set("X-Reflect", tc.want)
				_, _ = io.WriteString(w, tc.want+" "+r.URL.RawQuery)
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
			for _, value := range []string{secret, url.QueryEscape(secret), basicValue} {
				if strings.Contains(got.Body, value) || strings.Contains(strings.Join(got.Headers["x-reflect"], ""), value) {
					t.Fatal("fetch returned a credential")
				}
			}
		})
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

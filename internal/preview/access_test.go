package preview

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/runner/outbound"
)

const console = "https://dex.example.test:8443"

func configured(t *testing.T) *Service {
	t.Helper()
	cfg, err := ParseConfig("preview.example.test", console)
	if err != nil {
		t.Fatal(err)
	}
	s := New(t.Context(), netip.MustParseAddrPort("127.0.0.1:18888"), true)
	s.Configure(cfg)
	return s
}

func TestUserCanOnlyExposeSupportedServices(t *testing.T) {
	t.Parallel()
	// Given an authenticated installation or an invalid domain, no service is available.
	if _, err := New(t.Context(), netip.MustParseAddrPort("127.0.0.1:18888"), true).Open("bot", nil, 5173, 30); err == nil {
		t.Fatal("enabled by default")
	}
	for _, domain := range []string{"example.test", "DEX.example.test.", "app.dex.example.test", "preview.test:443", "*.preview.test", "https://preview.test", "127.0.0.1", ".", "x .test"} {
		if _, err := ParseConfig(domain, console); err == nil {
			t.Errorf("accepted %q", domain)
		}
	}
	for _, origin := range []string{"http://dex.example.test", "https://dex.example.test:65536", "https://dex.example.test/path", "https://dex.example.test@other.test"} {
		if _, err := ParseConfig("preview.test", origin); err == nil {
			t.Errorf("accepted %q", origin)
		}
	}
	// When enabled, reject unsupported agents, the console port and other durations.
	s := configured(t)
	if _, err := s.Open("bot", &outbound.Client{}, 5173, 30); err == nil {
		t.Fatal("old client accepted")
	}
	for _, bad := range [][2]int{{18888, 30}, {-1, 30}, {65536, 30}, {123, 0}, {123, 61}} {
		if _, err := s.Open("bot", nil, bad[0], bad[1]); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	for _, minutes := range []int{30, 60} {
		start := time.Now()
		p, err := s.Open("bot", nil, 5173, minutes)
		duration := time.Duration(minutes) * time.Minute
		if err != nil || p.Expires.Before(start.Add(duration)) || p.Expires.After(time.Now().Add(duration)) {
			t.Fatalf("deadline %v: %v", p, err)
		}
		if err := s.Stop("other", p.ID); err == nil {
			t.Fatal("other Bot stopped preview")
		}
		if err := s.Stop("bot", p.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func exchange(t *testing.T, h http.Handler, p Link) *http.Cookie {
	t.Helper()
	request := func(target, origin, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "POST", target, strings.NewReader(body))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("exchange %s from %q: %d want %d", target, origin, w.Code, want)
		}
		return w
	}
	start := console + login + "?id=" + p.ID + "&path="
	for _, path := range []string{"//evil.test", "/\\evil.test", "/%252fexample.test", "https://evil.test", "/%5cfoo"} {
		request(start+url.QueryEscape(path), console, "", 404)
	}
	code := request(start+url.QueryEscape("/app?a=1"), console, "", 200)
	if code.Header().Get("Dex-Callback") != p.URL+callback || code.Header().Get("Referrer-Policy") != "strict-origin" {
		t.Fatal("unsafe exchange")
	}
	form := "code=" + code.Body.String()
	for _, origin := range []string{"", "null", p.URL} {
		request(p.URL+callback, origin, form, 403)
	}
	w := request(p.URL+callback, console, form, 303)
	request(p.URL+callback, console, form, 403)
	if w.Header().Get("Location") != "/app?a=1" || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("unsafe return")
	}
	response := w.Result()
	defer response.Body.Close()
	cookies := response.Cookies()
	if len(cookies) != 1 {
		t.Fatal("missing cookie")
	}
	c := cookies[0]
	if c.Name != cookieName || !c.Secure || !c.HttpOnly || c.Domain != "" || c.Path != "/" || c.SameSite != http.SameSiteLaxMode {
		t.Fatal("unsafe cookie")
	}
	return c
}

func TestUserPreviewCannotReachConsoleOrOtherPreview(t *testing.T) {
	t.Parallel()
	// Given two previews under sibling domains and a signed-in console.
	s := configured(t)
	h := s.Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }), func(*http.Request) bool { return true })
	p, err := s.Open("bot", nil, 5173, 30)
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.Open("bot", nil, 5174, 30)
	if err != nil {
		t.Fatal(err)
	}
	c := exchange(t, h, p)
	run := func(method, target string, cookie *http.Cookie, headers map[string]string, want int) http.Header {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), method, target, nil)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s got %d want %d", method, target, w.Code, want)
		}
		return w.Header()
	}
	// When a preview attempts to use console APIs, another site or a service worker.
	for _, target := range []string{console + "/api/settings", p.URL + "/api"} {
		for _, method := range []string{"GET", "HEAD", "POST"} {
			run(method, target, c, map[string]string{"Sec-Fetch-Site": "same-site"}, 403)
		}
		run("GET", target, c, map[string]string{"Upgrade": "websocket", "Origin": other.URL}, 403)
	}
	run("GET", p.URL, c, map[string]string{"Service-Worker": "script"}, 403)
	run("GET", p.URL, c, map[string]string{"Upgrade": "websocket"}, 403)
	run("POST", p.URL, c, nil, 403)
	run("GET", other.URL, c, nil, 401)
	for _, method := range []string{"GET", "POST", "HEAD"} {
		run(method, p.URL, nil, nil, 401)
	}
	run("GET", console, nil, map[string]string{loopHeader: "1"}, 508)
	for _, host := range []string{"preview.example.test", "unknown.preview.example.test:8443", "x." + p.ID + ".preview.example.test:8443", p.ID + ".preview.example.test:80", p.ID + ".preview.example.test.:8443", "invalid.example.test"} {
		run("GET", "https://"+host+"/api/settings", nil, nil, 404)
	}
	// Then same-origin frames and top-level links still work.
	for _, headers := range []map[string]string{{"Sec-Fetch-Dest": "iframe", "Sec-Fetch-Site": "same-origin"}, {"Sec-Fetch-Site": "same-site", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"}} {
		hdr := run("GET", console+"/api/artifacts/item", nil, headers, 204)
		if hdr.Get("X-Frame-Options") != "SAMEORIGIN" || hdr.Get("Cross-Origin-Resource-Policy") != "same-origin" {
			t.Fatal("missing console isolation")
		}
	}
	run("POST", "http://127.0.0.1:18888/mcp", nil, nil, 204)
	s.Configure(Config{Domain: "new.example.test", Console: console})
	run("GET", p.URL, c, nil, 404)
}

func TestUserCanPreviewOnlyOnALocalConsole(t *testing.T) {
	t.Parallel()
	// Given a console with no public domain, only an unauthenticated loopback bind qualifies.
	for _, addr := range []string{"", "0.0.0.0:18888", "[::]:18888", "192.0.2.1:18888", "127.0.0.1:18888", "[::1]:18888"} {
		listen, _ := netip.ParseAddrPort(addr)
		for _, auth := range []bool{false, true} {
			s := New(t.Context(), listen, auth)
			link, err := s.Open("bot", nil, 5173, 30)
			if auth || !listen.Addr().IsLoopback() {
				if err == nil {
					t.Fatalf("opened %s on %q with auth=%t", link.URL, addr, auth)
				}
				continue
			}
			if err != nil || !strings.HasPrefix(link.URL, "http://127.0.0.1:") {
				t.Fatalf("loopback link %q: %v", link.URL, err)
			}
			// When a preview targets Dex or an existing preview, reject the loop.
			endpoint := netip.MustParseAddrPort(strings.TrimPrefix(link.URL, "http://"))
			for _, port := range []int{18888, int(endpoint.Port())} {
				if _, err := s.Open("bot", nil, port, 30); err == nil {
					t.Errorf("exposed listener %d", port)
				}
			}
			// Then other ports cannot use the console, even with same-site cookies.
			h := s.Handler(http.NotFoundHandler(), nil)
			for _, origin := range []string{link.URL, "http://" + addr} {
				r := httptest.NewRequestWithContext(t.Context(), "GET", "http://"+addr+"/api/settings", nil)
				r.Header.Set("Origin", origin)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				want := 404
				if origin == link.URL {
					want = 403
				}
				if w.Code != want || w.Header().Get("X-Frame-Options") != "SAMEORIGIN" || w.Header().Get("Cross-Origin-Resource-Policy") != "same-origin" {
					t.Fatalf("console from %s: %d %v", origin, w.Code, w.Header())
				}
			}
			if err := s.Stop("bot", link.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
}

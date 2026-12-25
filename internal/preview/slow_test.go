package preview

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestUserEndsPreviewWithBlockedClient(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		upgrade, expiry bool
	}{
		{"HTTP-stop", false, false},
		{"HTTP-expiry", false, true},
		{"WebSocket-stop", true, false},
		{"WebSocket-expiry", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given a streaming service and a client that reads only the response headers.
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			s := configured(t)
			source, progress, upstreamDone := streamingService(t, tc.upgrade)
			defer source.Close()
			port := source.Listener.Addr().(*net.TCPAddr).Port
			proxyDone := make(chan struct{})
			h := s.Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }), func(*http.Request) bool { return true })
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/stream" {
					defer close(proxyDone)
				}
				h.ServeHTTP(w, r)
			}))
			server.Config.ConnState = func(c net.Conn, state http.ConnState) {
				if state == http.StateNew {
					if err := c.(*net.TCPConn).SetWriteBuffer(4096); err != nil {
						t.Error(err)
					}
				}
			}
			server.Start()
			defer server.Close()
			client := slowClient(t)
			request := func(origin, path string, cookie *http.Cookie, upgrade bool, want int) *http.Response {
				t.Helper()
				r, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+path, nil)
				if err != nil {
					t.Fatal(err)
				}
				r.Host = strings.TrimPrefix(origin, "https://")
				r.Header.Set("Origin", origin)
				if cookie != nil {
					r.AddCookie(cookie)
				}
				if upgrade {
					r.Header.Set("Connection", "Upgrade")
					r.Header.Set("Upgrade", "websocket")
					r.Header.Set("Sec-WebSocket-Version", "13")
					r.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
				}
				res, err := client.Do(r)
				if err != nil {
					t.Fatal(err)
				}
				if res.StatusCode != want {
					_ = res.Body.Close()
					t.Fatalf("%s: got %d want %d", path, res.StatusCode, want)
				}
				return res
			}
			other, err := s.Open("bot", nil, port, 30)
			if err != nil {
				t.Fatal(err)
			}
			otherCookie := exchange(t, h, other)
			until := time.Now().Add(time.Minute)
			if tc.expiry {
				until = time.Now().Add(2 * time.Second)
			}
			link, err := s.open("bot", nil, port, until)
			if err != nil {
				t.Fatal(err)
			}
			want := http.StatusOK
			if tc.upgrade {
				want = http.StatusSwitchingProtocols
			}
			res := request(link.URL, "/stream", exchange(t, h, link), tc.upgrade, want)
			defer res.Body.Close()
			waitForBackpressure(ctx, t, progress, upstreamDone)
			// When the Owner stops the preview or the deadline passes.
			if tc.expiry {
				if time.Until(until) <= 0 {
					t.Fatal("expired before backpressure")
				}
				<-time.After(time.Until(until))
			} else if err := s.Stop("bot", link.ID); err != nil {
				t.Fatal(err)
			}
			// Then both handlers exit while the client is still open and has not read the body.
			end, stop := context.WithTimeout(ctx, 3*time.Second)
			defer stop()
			for _, side := range []struct {
				name string
				done <-chan struct{}
			}{{"upstream", upstreamDone}, {"proxy", proxyDone}} {
				select {
				case <-side.done:
					t.Log(side.name, "returned")
				case <-end.Done():
					t.Errorf("%s still blocked after 3s with client open", side.name)
				}
			}
			_ = request(console, "/api/health", nil, false, 204).Body.Close()
			_ = request(other.URL, "/ok", otherCookie, false, 204).Body.Close()
		})
	}
}

func streamingService(t *testing.T, upgrade bool) (*httptest.Server, <-chan struct{}, <-chan struct{}) {
	t.Helper()
	upstreamDone := make(chan struct{})
	progress := make(chan struct{}, 1)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/stream" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		defer close(upstreamDone)
		block := make([]byte, 64<<10)
		write := func(context.Context) error { _, err := w.Write(block); return err }
		if upgrade {
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = ws.CloseNow() }()
			write = func(ctx context.Context) error { return ws.Write(ctx, websocket.MessageBinary, block) }
		}
		for write(r.Context()) == nil {
			select {
			case progress <- struct{}{}:
			default:
			}
		}
	}))

	return source, progress, upstreamDone
}

func slowClient(t *testing.T) *http.Client {
	t.Helper()
	tr := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := new(net.Dialer).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		if err := c.(*net.TCPConn).SetReadBuffer(4096); err != nil {
			_ = c.Close()
			return nil, err
		}
		return c, nil
	}}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr}
}

func waitForBackpressure(ctx context.Context, t *testing.T, progress, upstreamDone <-chan struct{}) {
	t.Helper()
	// Wait for actual backpressure. A response header alone does not imply a blocked write.
	select {
	case <-progress:
	case <-ctx.Done():
		t.Fatal("stream did not start")
	}
	for {
		select {
		case <-progress:
		case <-time.After(100 * time.Millisecond):
			return
		case <-upstreamDone:
			t.Fatal("stream closed before cancellation")
		case <-ctx.Done():
			t.Fatal("stream did not stall")
		}
	}
}

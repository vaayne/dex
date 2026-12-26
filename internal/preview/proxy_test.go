package preview

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/vaayne/dex/internal/durable/env/node"
	"github.com/vaayne/dex/internal/runner/outbound"
)

func connectAgent(t *testing.T) *outbound.Client {
	t.Helper()
	accepted := make(chan *outbound.Client, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sock, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{outbound.Version}})
		if err != nil {
			t.Error(err)
			return
		}
		c, err := outbound.Connect(r.Context(), sock, "dev")
		if err != nil {
			t.Error(err)
			return
		}
		accepted <- c
	}))
	t.Cleanup(srv.Close)
	socket, _, err := websocket.Dial(t.Context(), srv.URL, &websocket.DialOptions{Subprotocols: []string{outbound.Version}}) //nolint:bodyclose // websocket owns the response.
	if err != nil {
		t.Fatal(err)
	}
	env := node.NewNodeExecutionEnv(node.ExecutionEnvOptions{Cwd: t.TempDir()})
	done := make(chan struct{})
	go func() { defer close(done); _ = outbound.Serve(t.Context(), socket, env) }()
	t.Cleanup(func() { _ = socket.CloseNow(); <-done })
	select {
	case client := <-accepted:
		t.Cleanup(client.Close)
		return client
	case <-time.After(10 * time.Second):
		t.Fatal("no Runner")
		return nil
	}
}

func TestUserPreviewClosesBothEnds(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{
		"local-expiry", "agent-expiry", "agent-stop", "local-disable", "agent-disconnect", "agent-shutdown",
		"loopback-agent-expiry", "loopback-local-stop", "loopback-agent-disconnect", "loopback-agent-shutdown",
	} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			// Given a real service, a pending HTTP request and an idle upgraded connection.
			action, loopback := strings.CutPrefix(mode, "loopback-")
			var client *outbound.Client
			if strings.HasPrefix(action, "agent") {
				client = connectAgent(t)
			}
			ctx, shutdown := context.WithCancel(t.Context())
			defer shutdown()
			s := New(ctx, netip.MustParseAddrPort("127.0.0.1:18888"), !loopback)
			if !loopback {
				s.Configure(Config{Console: console, Domain: "preview.example.test"})
			}
			body := make([]byte, 320<<10)
			if strings.HasSuffix(mode, "expiry") {
				body = body[:128]
			}
			for i := range body {
				body[i] = byte(i % 251)
			}
			pending, httpEnd, wsEnd := make(chan struct{}), make(chan struct{}), make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				for _, name := range []string{"Cookie", "Authorization", "X-Forwarded-For", "Forwarded", "Proxy-Authorization"} {
					if r.Header.Get(name) != "" {
						t.Errorf("%s reached service", name)
					}
				}
				if r.Header.Get("Origin") != "http://"+r.Host || !strings.HasPrefix(r.Host, "127.0.0.1:") {
					t.Errorf("wrong loopback origin %q", r.Host)
				}
				switch r.URL.Path {
				case "/ws":
					conn, err := websocket.Accept(w, r, nil)
					if err != nil {
						t.Error(err)
						return
					}
					defer func() { _ = conn.CloseNow() }()
					_, _, _ = conn.Read(r.Context())
					close(wsEnd)
				case "/pending":
					close(pending)
					<-r.Context().Done()
					close(httpEnd)
				default:
					w.Header().Set("Set-Cookie", "unexpected=1")
					w.Header().Set("Access-Control-Allow-Origin", "*")
					w.Header().Set("Service-Worker-Allowed", "/")
					data, readErr := io.ReadAll(r.Body)
					if readErr != nil {
						t.Error(readErr)
					}
					_, _ = w.Write(data)
				}
			}))
			t.Cleanup(upstream.Close)
			addr, ok := upstream.Listener.Addr().(*net.TCPAddr)
			if !ok {
				t.Fatal("missing TCP port")
			}
			until := time.Now().Add(time.Minute)
			if strings.HasSuffix(mode, "expiry") {
				until = time.Now().Add(3 * time.Second)
			}
			link, err := s.open("bot", client, addr.Port, until)
			if err != nil {
				t.Fatal(err)
			}
			h := s.Handler(http.NotFoundHandler(), func(*http.Request) bool { return true })
			base, host := link.URL, strings.TrimPrefix(link.URL, "http://")
			cookie := &http.Cookie{Name: "other", Value: "port"}
			if loopback {
				r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/api", nil)
				if err != nil {
					t.Fatal(err)
				}
				r.Host = "other.example.test"
				res, err := upstream.Client().Do(r)
				if err != nil {
					t.Fatal(err)
				}
				_ = res.Body.Close()
				if res.StatusCode != http.StatusNotFound {
					t.Fatalf("wrong preview host: %d", res.StatusCode)
				}
			} else {
				cookie = exchange(t, h, link)
				host = strings.TrimPrefix(link.URL, "https://")
				server := httptest.NewServer(h)
				t.Cleanup(server.Close)
				base = server.URL
			}
			headers := http.Header{"Cookie": {cookie.Name + "=" + cookie.Value + "; dex_session=private"}, "Origin": {link.URL}, "Authorization": {"Bearer private"}, "X-Forwarded-For": {"forged"}}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/echo", bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Host = host
			req.Header = headers.Clone()
			res, err := upstream.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(res.Body)
			_ = res.Body.Close()
			if err != nil || !bytes.Equal(got, body) {
				t.Fatalf("multi-frame echo: status %d bytes %d err %v", res.StatusCode, len(got), err)
			}
			for _, k := range []string{"Set-Cookie", "Access-Control-Allow-Origin", "Service-Worker-Allowed"} {
				if res.Header.Get(k) != "" {
					t.Errorf("unfiltered %s", k)
				}
			}
			ws, _, err := websocket.Dial(t.Context(), base+"/ws", &websocket.DialOptions{Host: host, HTTPHeader: headers}) //nolint:bodyclose // websocket owns the response.
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = ws.CloseNow() }()
			downstream := make(chan struct{})
			go func() {
				defer close(downstream)
				r, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/pending", nil)
				r.Host = host
				r.Header = headers.Clone()
				if resp, err := upstream.Client().Do(r); err == nil {
					_ = resp.Body.Close()
				}
			}()
			select {
			case <-pending:
			case <-time.After(10 * time.Second):
				t.Fatal("request did not reach service")
			}
			// When the deadline passes or the grant ends, no access can extend the lifetime.
			switch action {
			case "agent-stop", "local-stop":
				if err := s.Stop("bot", link.ID); err != nil {
					t.Fatal(err)
				}
			case "agent-disconnect":
				client.Close()
			case "agent-shutdown":
				shutdown()
			case "local-disable":
				s.Configure(Config{})
			default:
				<-time.After(time.Until(until))
			}
			// Then both clients and the service observe closure, and new requests fail.
			end, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if _, _, err := ws.Read(end); err == nil || end.Err() != nil {
				t.Fatalf("browser WebSocket: %v", err)
			}
			for who, ch := range map[string]<-chan struct{}{"browser HTTP": downstream, "upstream HTTP": httpEnd, "upstream WebSocket": wsEnd} {
				select {
				case <-ch:
				case <-end.Done():
					t.Errorf("%s stayed open", who)
				}
			}
			if loopback {
				ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp4", host)
				if err != nil {
					t.Fatalf("listener was not released: %v", err)
				}
				_ = ln.Close()
				return
			}
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, link.URL, nil)
			r.AddCookie(cookie)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 404 {
				t.Errorf("retired host got %d", w.Code)
			}
		})
	}
}

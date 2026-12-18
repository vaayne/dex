package server

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/recally-io/dex/internal/runner/outbound"
)

func TestLocalDesktopStatusProbesHost(t *testing.T) {
	restore := localDesktopStatus
	localDesktopStatus = func(context.Context) outbound.Desktop {
		return outbound.Desktop{Supported: true, Running: true, Port: outbound.DefaultDesktopPort}
	}
	t.Cleanup(func() { localDesktopStatus = restore })

	handler := New(Config{Token: "test-token-0123456789"})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/settings/runners/local/desktop", nil)
	req.Header.Set("Authorization", "Bearer test-token-0123456789")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("local desktop status = %d, want 200 (%s)", res.Code, res.Body.String())
	}
	var body struct {
		Supported bool `json:"supported"`
		Running   bool `json:"running"`
		Port      int  `json:"port"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.Supported || !body.Running || body.Port != outbound.DefaultDesktopPort {
		t.Fatalf("local desktop status = %+v, want supported+running on %d", body, outbound.DefaultDesktopPort)
	}
}

func TestLocalDesktopWSBridgesLoopback(t *testing.T) {
	// Fake VNC peer: banner first, then echo everything back.
	var listenConfig net.ListenConfig

	peer, err := listenConfig.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	go func() {
		conn, err := peer.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("RFB 003.008\n"))
		_, _ = io.Copy(conn, conn)
	}()

	restore := dialLocalDesktop
	dialLocalDesktop = func(ctx context.Context) (net.Conn, error) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, "tcp", peer.Addr().String())
	}
	t.Cleanup(func() { dialLocalDesktop = restore })

	server := httptest.NewServer(New(Config{Token: "test-token-0123456789"}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	header := http.Header{"Authorization": {"Bearer test-token-0123456789"}}
	socket, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/settings/runners/local/desktop/ws", &websocket.DialOptions{
		HTTPHeader:   header,
		Subprotocols: []string{"binary"},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = socket.CloseNow() }()

	_, banner, err := socket.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if string(banner) != "RFB 003.008\n" {
		t.Fatalf("banner = %q, want RFB banner from loopback peer", banner)
	}
	if err := socket.Write(ctx, websocket.MessageBinary, []byte("client-input")); err != nil {
		t.Fatal(err)
	}
	_, echoed, err := socket.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if string(echoed) != "client-input" {
		t.Fatalf("echo = %q, want client-input forwarded to loopback and back", echoed)
	}
}

func TestLocalDesktopWSRefusesBeyondFourStreams(t *testing.T) {
	for range 4 {
		localDesktopSlots <- struct{}{}
	}
	t.Cleanup(func() {
		for range 4 {
			<-localDesktopSlots
		}
	})

	server := httptest.NewServer(New(Config{Token: "test-token-0123456789"}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	header := http.Header{"Authorization": {"Bearer test-token-0123456789"}}
	socket, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/settings/runners/local/desktop/ws", &websocket.DialOptions{HTTPHeader: header})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = socket.CloseNow() }()

	_, _, err = socket.Read(ctx)
	if err == nil {
		t.Fatal("fifth local desktop stream opened, want refusal")
	}
}

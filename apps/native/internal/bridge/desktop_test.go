package bridge

import (
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

type desktopEventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *desktopEventLog) send(_ string, payload any) {
	text, _ := payload.(string)
	l.mu.Lock()
	l.events = append(l.events, text)
	l.mu.Unlock()
}

func (l *desktopEventLog) waitFor(t *testing.T, substr string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		l.mu.Lock()
		for _, event := range l.events {
			if strings.Contains(event, substr) {
				l.mu.Unlock()
				return event
			}
		}
		l.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for event containing %q; got %v", substr, l.events)
	return ""
}

// startFakeVNC starts a loopback peer that sends an RFB banner, echoes input,
// and reports when its connection ends. It returns the dial target.
func startFakeVNC(t *testing.T, ended chan<- struct{}) string {
	t.Helper()
	var listenConfig net.ListenConfig

	ln, err := listenConfig.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = conn.Write([]byte("RFB 003.008\n"))
				_, _ = io.Copy(conn, conn)
				select {
				case ended <- struct{}{}:
				default:
				}
			}(conn)
		}
	}()
	return ln.Addr().String()
}

func desktopMessage(t *testing.T, msg map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestDesktopBridgePumpsLoopbackBytes(t *testing.T) {
	ended := make(chan struct{}, 8)
	addr := startFakeVNC(t, ended)
	restore := dialDesktopGroup
	dials := 0
	dialDesktopGroup = func(ctx context.Context) (net.Conn, error) {
		dials++
		var dialer net.Dialer
		return dialer.DialContext(ctx, "tcp", addr)
	}
	t.Cleanup(func() { dialDesktopGroup = restore })

	bridge := New(http.NotFoundHandler())
	log := &desktopEventLog{}
	ctx := t.Context()

	// A route for any other Runner must never dial: the bridge is loopback-only.
	bridge.HandleMessage(ctx, desktopMessage(t, map[string]any{
		"op": "desktopOpen", "id": "wrong", "url": "/api/settings/runners/macbook/desktop/ws",
	}), false, log.send)
	event := log.waitFor(t, `"desktopOpen","wrong"`)
	if !strings.Contains(event, "unsupported desktop route") {
		t.Fatalf("wrong-route event = %s, want unsupported route", event)
	}
	if dials != 0 {
		t.Fatalf("wrong route dialed %d times, want 0", dials)
	}

	bridge.HandleMessage(ctx, desktopMessage(t, map[string]any{
		"op": "desktopOpen", "id": "s1", "url": localWorkspaceDesktopRoute,
	}), false, log.send)
	log.waitFor(t, `"desktopOpen","s1",true`)

	bannerEvent := log.waitFor(t, `"desktopData","s1"`)
	// Pull the base64 payload out of the eval string and check the banner.
	start := strings.Index(bannerEvent, `"desktopData","s1","`) + len(`"desktopData","s1","`)
	end := strings.LastIndex(bannerEvent, `"`)
	banner, err := base64.StdEncoding.DecodeString(bannerEvent[start:end])
	if err != nil {
		t.Fatal(err)
	}
	if string(banner) != "RFB 003.008\n" {
		t.Fatalf("desktopData banner = %q, want RFB banner", banner)
	}

	bridge.HandleMessage(ctx, desktopMessage(t, map[string]any{
		"op": "desktopSend", "id": "s1", "body": base64.StdEncoding.EncodeToString([]byte("key-input")),
	}), false, log.send)
	echoEvent := log.waitFor(t, base64.StdEncoding.EncodeToString([]byte("key-input")))
	if !strings.Contains(echoEvent, `"desktopData","s1"`) {
		t.Fatalf("echo event = %s, want desktopData on s1", echoEvent)
	}

	bridge.HandleMessage(ctx, desktopMessage(t, map[string]any{
		"op": "desktopClose", "id": "s1",
	}), false, log.send)
	log.waitFor(t, `"desktopEnd","s1"`)
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("loopback peer connection did not end after desktopClose")
	}
}

func TestDesktopBridgeCapsConcurrentStreams(t *testing.T) {
	addr := startFakeVNC(t, make(chan struct{}, 16))
	restore := dialDesktopGroup
	dialDesktopGroup = func(ctx context.Context) (net.Conn, error) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, "tcp", addr)
	}
	t.Cleanup(func() { dialDesktopGroup = restore })

	bridge := New(http.NotFoundHandler())
	log := &desktopEventLog{}
	ctx := t.Context()
	for i := range desktopMaxStreams {
		id := strings.Repeat("s", i+1)
		bridge.HandleMessage(ctx, desktopMessage(t, map[string]any{
			"op": "desktopOpen", "id": id, "url": localWorkspaceDesktopRoute,
		}), false, log.send)
		log.waitFor(t, `"desktopOpen","`+id+`",true`)
	}

	bridge.HandleMessage(ctx, desktopMessage(t, map[string]any{
		"op": "desktopOpen", "id": "overflow", "url": localWorkspaceDesktopRoute,
	}), false, log.send)
	event := log.waitFor(t, `"desktopOpen","overflow"`)
	if !strings.Contains(event, "local desktop busy") {
		t.Fatalf("overflow event = %s, want busy refusal", event)
	}

	for i := range desktopMaxStreams {
		id := strings.Repeat("s", i+1)
		bridge.HandleMessage(ctx, desktopMessage(t, map[string]any{
			"op": "desktopClose", "id": id,
		}), false, log.send)
	}
}

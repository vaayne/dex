package bridge

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// Local desktop streaming over the workspace bridge.
//
// The dex-local:// origin cannot upgrade a WebSocket, so the local
// workspace transports the host machine's desktop as bridge messages
// instead: desktopOpen dials this host's loopback VNC port, desktopData
// events carry server bytes to the page, desktopSend carries page bytes
// back. The dial target is fixed by the bridge — the message URL is only
// validated against the one desktop route — so the page cannot turn the
// bridge into arbitrary local forwarding. The native view already gates
// who may post bridge messages (main frame, workspace origin); the caps
// below mirror the server-side desktop limits (4 streams, 256 KiB chunks).

const (
	localWorkspaceDesktopRoute = "/api/settings/runners/local/desktop/ws"
	desktopMaxStreams          = 4
	desktopChunkBytes          = 256 << 10
	desktopSendMaxBytes        = 1 << 20
	desktopDialTimeout         = 5 * time.Second
	// desktopPort mirrors the VNC display :0 port the agent probes.
	desktopPort = 5900
)

// dialDesktopGroup dials the host loopback VNC server. Tests substitute a
// fake peer.
var dialDesktopGroup = func(ctx context.Context) (net.Conn, error) {
	var dialer net.Dialer
	return dialer.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(desktopPort)))
}

type desktopStreamState struct {
	conn net.Conn
	once sync.Once
}

func validDesktopURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Path == localWorkspaceDesktopRoute
}

// openDesktop dials the loopback VNC server for one page socket and pumps
// its bytes to the page as desktopData events.
func (b *Bridge) openDesktop(ctx context.Context, id, rawURL string, send func(string, any)) {
	if !validDesktopURL(rawURL) {
		send("eval", localJSEvent("desktopOpen", id, "unsupported desktop route"))
		return
	}
	b.desktopMu.Lock()
	if b.desktopStreams == nil {
		b.desktopStreams = make(map[string]*desktopStreamState)
	}
	if len(b.desktopStreams) >= desktopMaxStreams {
		b.desktopMu.Unlock()
		send("eval", localJSEvent("desktopOpen", id, "local desktop busy"))
		return
	}
	// Reserve the slot before dialing so concurrent opens cannot overshoot.
	reserved := &desktopStreamState{}
	b.desktopStreams[id] = reserved
	b.desktopMu.Unlock()

	dialCtx, cancel := context.WithTimeout(ctx, desktopDialTimeout)
	conn, err := dialDesktopGroup(dialCtx)
	cancel()
	if err != nil {
		b.removeDesktop(id, reserved)
		send("eval", localJSEvent("desktopOpen", id, "local desktop unavailable"))
		return
	}

	b.desktopMu.Lock()
	if b.desktopStreams[id] != reserved {
		// Closed while dialing; drop the fresh connection.
		b.desktopMu.Unlock()
		_ = conn.Close()
		return
	}
	reserved.conn = conn
	b.desktopMu.Unlock()

	send("eval", localJSEvent("desktopOpen", id, true))
	go func() {
		<-ctx.Done()
		b.finishDesktop(id, true, send)
	}()
	go b.pumpDesktop(id, conn, send)
}

func (b *Bridge) pumpDesktop(id string, conn net.Conn, send func(string, any)) {
	buf := make([]byte, desktopChunkBytes)
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			send("eval", localJSEvent("desktopData", id, base64.StdEncoding.EncodeToString(buf[:n])))
		}
		if err != nil {
			b.finishDesktop(id, !errors.Is(err, io.EOF), send)
			return
		}
	}
}

// sendDesktop writes one page-supplied chunk to the VNC connection.
func (b *Bridge) sendDesktop(id string, data []byte, send func(string, any)) {
	if len(data) == 0 {
		return
	}
	if len(data) > desktopSendMaxBytes {
		b.finishDesktop(id, true, send)
		return
	}
	b.desktopMu.Lock()
	state := b.desktopStreams[id]
	b.desktopMu.Unlock()
	if state == nil || state.conn == nil {
		return
	}
	for len(data) > 0 {
		n, err := state.conn.Write(data)
		data = data[n:]
		if err != nil {
			b.finishDesktop(id, true, send)
			return
		}
	}
}

func (b *Bridge) closeDesktop(id string, send func(string, any)) {
	b.finishDesktop(id, false, send)
}

// finishDesktop tears a stream down exactly once: unregister, close the
// connection, and tell the page. failed marks an unexpected end.
func (b *Bridge) finishDesktop(id string, failed bool, send func(string, any)) {
	b.desktopMu.Lock()
	state := b.desktopStreams[id]
	b.desktopMu.Unlock()
	if state == nil {
		return
	}
	state.once.Do(func() {
		b.removeDesktop(id, state)
		if state.conn != nil {
			_ = state.conn.Close()
		}
		send("eval", localJSEvent("desktopEnd", id, failed))
	})
}

// removeDesktop unregisters state only if it is still the registered one,
// so a stale teardown cannot evict a replacement stream reused under an id.
func (b *Bridge) removeDesktop(id string, state *desktopStreamState) {
	b.desktopMu.Lock()
	if b.desktopStreams[id] == state {
		delete(b.desktopStreams, id)
	}
	b.desktopMu.Unlock()
}

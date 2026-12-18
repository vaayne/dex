package server

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/runner"
	"github.com/recally-io/dex/internal/runner/outbound"
	"github.com/recally-io/dex/internal/settings"
)

// localDesktopStatus and dialLocalDesktop are the workspace host's own
// loopback desktop. They are variables so tests can substitute a fake VNC
// peer instead of binding the real port.
var (
	localDesktopStatus = outbound.DesktopStatus
	dialLocalDesktop   = func(ctx context.Context) (net.Conn, error) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(outbound.DefaultDesktopPort)))
	}
)

// localDesktopSlots bounds simultaneous local desktop streams the same way
// an agent bounds its forwarded streams.
var localDesktopSlots = make(chan struct{}, 4)

func (h *handler) GetRunnerDesktop(ctx context.Context, req api.GetRunnerDesktopRequestObject) (api.GetRunnerDesktopResponseObject, error) {
	// The built-in local Runner is this workspace host itself: probe its own
	// loopback VNC directly. No agent or tunnel is involved, so this answers
	// even in builds without the remote Runner manager.
	if req.RunnerId == runner.LocalID {
		return api.GetRunnerDesktop200JSONResponse(runnerDesktopView(localDesktopStatus(ctx))), nil
	}
	if h.Runners == nil {
		return api.GetRunnerDesktop200JSONResponse{Supported: false, Running: false}, nil
	}
	// Only registered outbound Runners have a desktop; anything else (SSH,
	// sandbox) has no agent tunnel to ride.
	env, ok, err := findRunner(ctx, h, req.RunnerId)
	if err != nil {
		return nil, err
	}
	if !ok || env.Kind != runner.KindRunner {
		return api.GetRunnerDesktopdefaultJSONResponse{StatusCode: http.StatusNotFound, Body: api.Error{Error: "remote desktop is only available for outbound Runners"}}, nil
	}
	status, err := h.Runners.DesktopStatus(ctx, req.RunnerId)
	if err != nil {
		return nil, err
	}
	return api.GetRunnerDesktop200JSONResponse(runnerDesktopView(status)), nil
}

func findRunner(ctx context.Context, h *handler, id string) (settings.Runner, bool, error) {
	envs, err := h.Settings.ListRunners(ctx)
	if err != nil {
		return settings.Runner{}, false, err
	}
	for _, env := range envs {
		if env.ID == id {
			return env, true, nil
		}
	}
	return settings.Runner{}, false, nil
}

func runnerDesktopView(status outbound.Desktop) api.RunnerDesktop {
	out := api.RunnerDesktop{
		Supported:     status.Supported,
		Running:       status.Running,
		Hint:          optional(status.Hint),
		TailRemoteUrl: optional(status.TailRemoteURL),
	}
	if status.Port != 0 {
		out.Port = new(status.Port)
	}
	return out
}

// desktopWS bridges one browser WebSocket to one Runner desktop stream. The
// route sits under /api/, so requireToken applies; coder/websocket also refuses
// cross-origin browser connects by default. Bytes are forwarded as-is: Dex
// never inspects RFB content, and nothing but the authenticated Owner of this
// Dex can open the bridge.
func (h *handler) desktopWS(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("runnerId")
	if id == runner.LocalID {
		h.localDesktopWS(w, r)
		return
	}
	if h.Runners == nil {
		writeError(w, http.StatusServiceUnavailable, "remote machines are unavailable in this build")
		return
	}
	env, ok, err := findRunner(r.Context(), h, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "runner desktop unavailable")
		return
	}
	if !ok || env.Kind != runner.KindRunner {
		writeError(w, http.StatusNotFound, "remote desktop is only available for outbound Runners")
		return
	}
	// Accept first so a browser client gets a definite close reason instead of
	// an HTTP error page it cannot read, then open the Runner stream.
	socket, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{"binary"},
		InsecureSkipVerify: false,
	})
	if err != nil {
		return
	}
	socket.SetReadLimit(1 << 20)
	stream, err := h.Runners.OpenDesktopStream(r.Context(), id)
	if err != nil {
		_ = socket.Close(websocket.StatusInternalError, "runner desktop unavailable")
		return
	}
	bridgeDesktop(r.Context(), socket, stream)
}

// localDesktopWS bridges one browser WebSocket straight to this host's
// loopback VNC server. The target is fixed: the route carries no host or
// port, so the endpoint cannot become arbitrary local forwarding. Serving
// the native local workspace goes through the app bridge instead (its
// dex-local:// origin cannot upgrade a WebSocket); this route serves
// browser workspaces connected to this server.
func (h *handler) localDesktopWS(w http.ResponseWriter, r *http.Request) {
	socket, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{"binary"},
		InsecureSkipVerify: false,
	})
	if err != nil {
		return
	}
	socket.SetReadLimit(1 << 20)

	select {
	case localDesktopSlots <- struct{}{}:
		defer func() { <-localDesktopSlots }()
	default:
		_ = socket.Close(websocket.StatusInternalError, "local desktop busy")
		return
	}

	dialCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	conn, err := dialLocalDesktop(dialCtx)
	cancel()
	if err != nil {
		_ = socket.Close(websocket.StatusInternalError, "local desktop unavailable")
		return
	}
	bridgeDesktop(r.Context(), socket, &loopbackDesktopStream{conn: conn})
}

// loopbackDesktopStream adapts a direct TCP connection to the stream shape
// bridgeDesktop expects from a forwarded Runner stream.
type loopbackDesktopStream struct {
	conn net.Conn
}

func (s *loopbackDesktopStream) Send(_ context.Context, data []byte) error {
	_, err := s.conn.Write(data)
	return err
}

func (s *loopbackDesktopStream) Recv(_ context.Context) ([]byte, error) {
	buf := make([]byte, 256<<10)
	n, err := s.conn.Read(buf)
	if n == 0 {
		return nil, err
	}
	return buf[:n], nil
}

func (s *loopbackDesktopStream) Close(_ context.Context) error {
	return s.conn.Close()
}

// desktopStream is the byte pipe bridgeDesktop forwards between the browser
// socket and a desktop source, whether forwarded from a Runner agent or
// dialed on this host's loopback.
type desktopStream interface {
	Send(ctx context.Context, data []byte) error
	Recv(ctx context.Context) ([]byte, error)
	Close(ctx context.Context) error
}

func bridgeDesktop(parent context.Context, socket *websocket.Conn, stream desktopStream) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var once sync.Once
	closeBoth := func() {
		once.Do(func() {
			// Stop the loops and the browser socket first. The Runner close
			// notification is best-effort and may wait briefly for a slow agent;
			// it must not delay the local teardown.
			cancel()
			_ = socket.CloseNow()
			_ = stream.Close(parent)
		})
	}
	defer closeBoth()
	go func() {
		defer closeBoth()
		for {
			_, data, err := socket.Read(ctx)
			if err != nil {
				return
			}
			if err := stream.Send(ctx, data); err != nil {
				return
			}
		}
	}()
	for {
		data, err := stream.Recv(ctx)
		if err != nil {
			return
		}
		writeCtx, writeCancel := context.WithTimeout(ctx, 30*time.Second)
		err = socket.Write(writeCtx, websocket.MessageBinary, data)
		writeCancel()
		if err != nil {
			return
		}
	}
}

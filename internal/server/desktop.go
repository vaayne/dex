package server

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/runner"
	"github.com/recally-io/dex/internal/runner/outbound"
	"github.com/recally-io/dex/internal/settings"
)

func (h *handler) GetRunnerDesktop(ctx context.Context, req api.GetRunnerDesktopRequestObject) (api.GetRunnerDesktopResponseObject, error) {
	if h.Runners == nil {
		return api.GetRunnerDesktop200JSONResponse{Supported: false, Running: false}, nil
	}
	// Only registered outbound Runners have a desktop; anything else (local,
	// SSH, sandbox) has no agent tunnel to ride.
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
	if h.Runners == nil {
		writeError(w, http.StatusServiceUnavailable, "remote machines are unavailable in this build")
		return
	}
	id := r.PathValue("runnerId")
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

func bridgeDesktop(parent context.Context, socket *websocket.Conn, stream *outbound.PortStream) {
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

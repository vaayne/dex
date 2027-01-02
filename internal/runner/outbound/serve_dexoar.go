package outbound

import (
	"context"
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"time"
	"uuid"

	"github.com/sourcegraph/jsonrpc2"
	"github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/internal/cliproc"
	"github.com/vaayne/dex/internal/dexoar"
)

const maxDexOAREvents = 512

func (m *machine) buildDexOARConfig(cfg dexoar.Config) dexoar.Config {
	dirs := cfg.SearchDirs
	if len(dirs) == 0 {
		dirs = cliproc.ExecutablePath(m.path, "")
	}
	cfg.SearchDirs = dirs
	if len(cfg.Env) == 0 {
		cfg.Env = dexoar.DefaultEnv(dirs, m.home)
	}
	return cfg
}

func (m *machine) dexOARCall(ctx context.Context, params DexOARCallParams) (DexOARCallResult, error) {
	if params.Method == "" {
		return DexOARCallResult{}, errors.New("dex-oar method is required")
	}
	client, err := m.dexoar.Client(ctx)
	if err != nil {
		switch {
		case errors.Is(err, dexoar.ErrNodeNotFound):
			return DexOARCallResult{}, env.NewFileError(env.FileErrorCode(CodeDexOARNodeNotFound), err.Error(), "", nil)
		case errors.Is(err, dexoar.ErrNodeUnsupported):
			return DexOARCallResult{}, env.NewFileError(env.FileErrorCode(CodeDexOARNodeUnsupported), err.Error(), "", nil)
		default:
			return DexOARCallResult{}, err
		}
	}

	switch params.Method {
	case "session.open":
		var openParams dexoar.OpenParams
		if len(params.Params) > 0 {
			if err := json.Unmarshal(params.Params, &openParams); err != nil {
				return DexOARCallResult{}, err
			}
		}
		if openParams.Cwd != "" {
			cwd, err := m.local.CanonicalPath(ctx, openParams.Cwd)
			if err != nil {
				return DexOARCallResult{}, err
			}
			openParams.Cwd = cwd
		}
		if openParams.HandleID == "" {
			openParams.HandleID = uuid.NewV4().String()
		}
		res, err := client.OpenSession(ctx, openParams, m.enqueueDexOAREvent)
		if err != nil {
			if ctx.Err() != nil {
				// stdin FIFO order guarantees session.close follows session.open in
				// the local daemon even when the remote caller has disconnected.
				cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				_ = client.CloseSession(cleanCtx, openParams.HandleID)
				cancel()
			}
			return dexOARErrorResult(err)
		}
		raw, err := json.Marshal(res)
		if err != nil {
			return DexOARCallResult{}, err
		}
		return DexOARCallResult{Result: jsonv1.RawMessage(raw)}, nil

	case "session.close":
		var closeParams struct {
			HandleID string `json:"handleId"`
		}
		if len(params.Params) > 0 {
			if err := json.Unmarshal(params.Params, &closeParams); err != nil {
				return DexOARCallResult{}, err
			}
		}
		if err := client.CloseSession(ctx, closeParams.HandleID); err != nil {
			return dexOARErrorResult(err)
		}
		return DexOARCallResult{Result: jsonv1.RawMessage(`{"ok":true}`)}, nil

	case "runtime.login", "runtime.install":
		var loginParams struct {
			HandleID string `json:"handleId"`
		}
		if len(params.Params) > 0 {
			if err := json.Unmarshal(params.Params, &loginParams); err != nil {
				return DexOARCallResult{}, err
			}
		}
		var unsub func()
		if loginParams.HandleID != "" {
			unsub = client.Subscribe(loginParams.HandleID, m.enqueueDexOAREvent)
			defer unsub()
		}
		var rawResult jsontext.Value
		if err := client.Call(ctx, params.Method, params.Params, &rawResult); err != nil {
			return dexOARErrorResult(err)
		}
		return DexOARCallResult{Result: rawResult}, nil

	default:
		var paramArg any
		if len(params.Params) > 0 {
			paramArg = params.Params
		}
		var rawResult jsontext.Value
		if err := client.Call(ctx, params.Method, paramArg, &rawResult); err != nil {
			return dexOARErrorResult(err)
		}
		return DexOARCallResult{Result: rawResult}, nil
	}
}

func dexOARErrorResult(err error) (DexOARCallResult, error) {
	if rpcErr, ok := errors.AsType[*dexoar.RPCError](err); ok {
		return DexOARCallResult{
			Error: &DexOARError{
				Code:    rpcErr.Code,
				Message: rpcErr.Message,
				Data:    rpcErr.Data,
			},
		}, nil
	}
	return DexOARCallResult{}, err
}

func (m *machine) enqueueDexOAREvent(ev dexoar.SessionEvent) {
	m.oarEventMu.Lock()
	if m.oarEventClosed {
		m.oarEventMu.Unlock()
		return
	}
	msg := DexOAREventParams{
		HandleID:  ev.HandleID,
		SessionID: ev.SessionID,
		Event:     ev.Event,
	}
	select {
	case m.dexoarEvents <- msg:
		m.oarEventMu.Unlock()
	default:
		m.oarEventMu.Unlock()
		if m.conn != nil {
			_ = m.conn.Close()
		}
	}
}

func (m *machine) closeDexOAREvents() {
	m.oarEventMu.Lock()
	if !m.oarEventClosed {
		m.oarEventClosed = true
		close(m.dexoarEvents)
	}
	m.oarEventMu.Unlock()
}

func (m *machine) pumpDexOAREvents(ctx context.Context, conn *jsonrpc2.Conn) {
	defer close(m.dexoarEventDone)
	for ev := range m.dexoarEvents {
		if ctx.Err() != nil {
			return
		}
		if err := conn.Notify(ctx, MethodDexOAREvent, ev); err != nil {
			_ = conn.Close()
			return
		}
	}
}

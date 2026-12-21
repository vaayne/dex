package outbound

import (
	"context"
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"os"
	"strings"

	"github.com/MichaelKinsy/PiG/durable/env"
	"github.com/recally-io/dex/internal/cliproc"
	"github.com/recally-io/dex/internal/dexoar"
	"github.com/sourcegraph/jsonrpc2"
)

const maxDexOAREvents = 512

func (m *machine) buildDexOARConfig(cfg dexoar.Config) dexoar.Config {
	dirs := cfg.SearchDirs
	if len(dirs) == 0 {
		dirs = cliproc.ExecutablePath(m.path, "")
	}
	cfg.SearchDirs = dirs
	if len(cfg.Env) == 0 {
		envList := []string{"PATH=" + strings.Join(dirs, string(os.PathListSeparator))}
		for _, key := range []string{"HOME", "TMPDIR", "USER", "LOGNAME", "LANG"} {
			var value string
			var ok bool
			if key == "HOME" {
				value, ok = m.home, m.home != ""
			} else {
				value, ok = os.LookupEnv(key)
			}
			if ok {
				envList = append(envList, key+"="+value)
			}
		}
		cfg.Env = envList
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
		res, err := client.OpenSession(ctx, openParams, m.enqueueDexOAREvent)
		if err != nil {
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

	case "runtime.login":
		var loginParams dexoar.LoginParams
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
		if err := client.Call(ctx, params.Method, loginParams, &rawResult); err != nil {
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

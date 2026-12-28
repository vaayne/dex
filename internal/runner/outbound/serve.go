package outbound

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/sourcegraph/jsonrpc2"
	"github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/internal/cliproc"
	"github.com/vaayne/dex/internal/dexoar"
	"github.com/vaayne/dex/internal/runner/resources"
)

var errProtocol = errors.New("unexpected machine call")

// Serve executes the calls that arrive on the socket until the socket closes. It owns the
// socket and the execution environment of the session.
func Serve(ctx context.Context, socket *websocket.Conn, local env.ExecutionEnv) error {
	home, _ := os.UserHomeDir()
	key, _ := cliproc.HostKey(home)
	return ServeWithInfo(ctx, socket, local, Ready{CLIHostKey: key}, "")
}

const defaultDexOARIdleTimeout = 5 * time.Minute

// IdleTask attempts work at At when the runner has no active calls or OAR daemon.
// Attempt returns a retry time, or an abort function when it has staged a change.
// Busy or interrupted attempts wait for RetryDelay. On success Serve drains replies
// and cleans up the session so the caller can apply the change.
type IdleTask struct {
	At         time.Time
	RetryDelay time.Duration
	Attempt    func(context.Context) (next time.Time, abort func())
}

// ServeWithInfo serves a connection with the host key and login PATH from before dial.
func ServeWithInfo(ctx context.Context, socket *websocket.Conn, local env.ExecutionEnv, meta Ready, loginPath string) error {
	return ServeWithIdleTask(ctx, socket, local, meta, loginPath, nil)
}

// ServeWithIdleTask also runs idle work when idle is set.
func ServeWithIdleTask(ctx context.Context, socket *websocket.Conn, local env.ExecutionEnv, meta Ready, loginPath string, idle *IdleTask) error {
	return serveWithConfig(ctx, socket, local, meta, loginPath, dexoar.Config{IdleTimeout: defaultDexOARIdleTimeout}, idle)
}

func serveWithConfig(ctx context.Context, socket *websocket.Conn, local env.ExecutionEnv, meta Ready, loginPath string, oarCfg dexoar.Config, idle *IdleTask) error {
	return serveStream(ctx, func(ctx context.Context) jsonrpc2.ObjectStream { return NewStream(ctx, socket) },
		func(ctx context.Context, stop func()) { go heartbeat(ctx, socket, stop) }, local, meta, loginPath, oarCfg, idle)
}

// ServeStdio serves a Runner connection established by an authenticated SSH process.
func ServeStdio(ctx context.Context, stream io.ReadWriteCloser, local env.ExecutionEnv) error {
	return serveStream(ctx, func(context.Context) jsonrpc2.ObjectStream {
		return jsonrpc2.NewBufferedStream(stream, jsonrpc2.VarintObjectCodec{})
	}, nil, local, Ready{}, "", dexoar.Config{IdleTimeout: defaultDexOARIdleTimeout}, nil)
}

func serveStream(ctx context.Context, stream func(context.Context) jsonrpc2.ObjectStream,
	startHeartbeat func(context.Context, func()), local env.ExecutionEnv, meta Ready, loginPath string, oarCfg dexoar.Config, idle *IdleTask) error {
	ctx, cancel := context.WithCancel(ctx)
	home, _ := os.UserHomeDir()
	path := cmp.Or(loginPath, os.Getenv("PATH"))
	m := &machine{
		local:           local,
		home:            home,
		path:            path,
		active:          make(map[uint64]context.CancelFunc),
		dexoarEvents:    make(chan DexOAREventParams, maxDexOAREvents),
		dexoarEventDone: make(chan struct{}),
	}
	m.dexoar = dexoar.NewSupervisor(m.buildDexOARConfig(oarCfg))
	conn := jsonrpc2.NewConn(ctx, stream(ctx), m)
	m.conn = conn
	go m.pumpDexOAREvents(ctx, conn)
	defer func() {
		cancel()
		_ = conn.Close()
		m.previews.shutdown()
		// Prevent WaitGroup registration from racing the drain and cleanup.
		m.mu.Lock()
		m.draining = true
		m.mu.Unlock()
		m.calls.Wait()
		_ = m.dexoar.Close()
		m.closeDexOAREvents()
		<-m.dexoarEventDone
		_ = local.Cleanup(context.WithoutCancel(ctx))
	}()
	ready, readyCancel := context.WithTimeout(ctx, messageTimeout)
	defer readyCancel()
	info := Ready{
		OS:               runtime.GOOS,
		Arch:             runtime.GOARCH,
		Home:             home,
		Workspace:        local.Cwd(),
		Version:          meta.Version,
		CanSelfUpdate:    meta.CanSelfUpdate,
		SelfUpdateReason: meta.SelfUpdateReason,
		Capabilities:     append([]string{CapDesktopStatus, CapDexOAR, CapPreview, CapResources, CapExecStdin}, meta.Capabilities...),
		CLIHostKey:       meta.CLIHostKey,
		CLIMCPCommand:    meta.CLIMCPCommand,
		CLIMCPURL:        meta.CLIMCPURL,
	}
	if err := conn.Notify(ready, MethodReady, info); err != nil {
		return err
	}
	if startHeartbeat != nil {
		startHeartbeat(ctx, cancel)
	}
	if idle == nil {
		select {
		case <-conn.DisconnectNotify():
		case <-ctx.Done():
		}
		return nil
	}
	m.serveIdle(ctx, conn.DisconnectNotify(), *idle)
	return nil
}

// machine answers the calls of one session.
type machine struct {
	previews        previewSockets
	local           env.ExecutionEnv
	home            string
	path            string
	conn            *jsonrpc2.Conn
	dexoar          *dexoar.Supervisor
	oarEventMu      sync.Mutex
	oarEventClosed  bool
	dexoarEvents    chan DexOAREventParams
	dexoarEventDone chan struct{}
	mu              sync.Mutex
	active          map[uint64]context.CancelFunc
	calls           sync.WaitGroup
	draining        bool
	cancelIdle      context.CancelFunc
}

func (m *machine) Handle(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request) {
	if req.Method == CapPreview {
		m.previews.handle(ctx, conn, req)
		return
	}
	var id Identity
	if err := decode(req.Params, &id); err != nil || id.Tag == 0 {
		if !req.Notif {
			_ = conn.ReplyWithError(ctx, req.ID, &jsonrpc2.Error{Code: jsonrpc2.CodeInvalidParams, Message: "invalid call tag"})
		}
		return
	}
	m.mu.Lock()
	if req.Notif {
		if stop := m.active[id.Tag]; req.Method == MethodCancel && stop != nil {
			stop()
		}
		m.mu.Unlock()
		return
	}
	if m.draining || ctx.Err() != nil {
		m.mu.Unlock()
		return
	}
	// A resource poll can wait for the next interval. Only work may interrupt an idle update.
	if len(m.active) >= maxInFlight || m.active[id.Tag] != nil || (req.Method == CapResources && m.cancelIdle != nil) {
		m.mu.Unlock()
		_ = conn.ReplyWithError(ctx, req.ID, machineError(ctx, errors.New("the machine is busy or the call tag is already active")))
		return
	}
	// Register the operation in the read loop before the next cancel can arrive.
	if m.cancelIdle != nil {
		m.cancelIdle()
	}
	callCtx, stop := context.WithCancel(ctx)
	m.active[id.Tag] = stop
	m.calls.Go(func() {
		defer stop()
		m.reply(callCtx, ctx, conn, req, id.Tag)
	})
	m.mu.Unlock()
}

func (m *machine) reply(callCtx, sessionCtx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, tag uint64) {
	value, err := m.execute(callCtx, conn, req, tag)
	// Release the slot before writing the reply so Handle never blocks on network
	// I/O and still observes the freed slot if the peer sends another call at once.
	m.mu.Lock()
	delete(m.active, tag)
	m.mu.Unlock()
	if err != nil {
		err = conn.ReplyWithError(sessionCtx, req.ID, machineError(callCtx, err))
	} else {
		err = conn.Reply(sessionCtx, req.ID, value)
		if errors.Is(err, ErrMessageTooLarge) {
			err = conn.ReplyWithError(sessionCtx, req.ID, machineError(callCtx, err))
		}
	}
	if err != nil {
		// Without a final result the peer must treat the operation as unknown.
		_ = conn.Close()
	}
}

func (m *machine) execute(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, tag uint64) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := conn.Notify(ctx, MethodStarted, IdentityOf(tag)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	switch req.Method {
	case CapResources:
		// The Agent workspace and the default Bot workspaces are siblings.
		return resources.Read(filepath.Join(filepath.Dir(m.local.Cwd()), "workspaces")), nil
	case MethodDesktopStatus:
		var params PathParams
		if err := decode(req.Params, &params); err != nil {
			return nil, err
		}
		return DesktopStatus(ctx), nil
	case MethodDexOARCall:
		var params DexOARCallParams
		if err := decode(req.Params, &params); err != nil {
			return nil, err
		}
		return m.dexOARCall(ctx, params)
	case MethodExec:
		var params ExecParams
		if err := decode(req.Params, &params); err != nil {
			return nil, err
		}
		var command any = params.Shell
		if len(params.Argv) != 0 {
			command = params.Argv
		}
		result, err := m.local.Exec(ctx, command, &env.ShellExecOptions{
			Stdin: params.Stdin, Cwd: params.Cwd, Env: params.Env, InheritEnv: params.InheritEnv, Timeout: params.Timeout,
			OnOutput: func(outputCtx context.Context, text string, info env.ShellOutputInfo) {
				if outputCtx.Err() != nil {
					return
				}
				if err := conn.Notify(outputCtx, MethodOutput, OutputParams{
					Tag: tag, Stream: string(info.Stream), Text: text,
				}); err != nil && !errors.Is(err, ErrMessageTooLarge) {
					_ = conn.Close()
				}
			},
		})
		if err != nil {
			return nil, err
		}
		return ExecResult{ExitCode: result.ExitCode}, nil
	case MethodRead:
		var params PathParams
		if err := decode(req.Params, &params); err != nil {
			return nil, err
		}
		reader, err := m.local.OpenBinaryReader(ctx, params.Path, &env.OpenBinaryReaderOptions{NoFollow: params.NoFollow})
		if err != nil {
			return nil, err
		}
		defer func() { _ = reader.Close(context.WithoutCancel(ctx)) }()
		info, err := reader.Info(ctx)
		if err != nil {
			return nil, err
		}
		if info.Size > MaxFileBytes {
			return nil, errFileLimit
		}
		data, err := reader.Read(ctx, 0, info.Size)
		if err != nil {
			return nil, err
		}
		return DataResult{Data: data}, nil
	case MethodWrite, MethodAppend:
		var params WriteParams
		if err := decode(req.Params, &params); err != nil {
			return nil, err
		}
		if len(params.Data) > MaxFileBytes {
			return nil, errFileLimit
		}
		if req.Method == MethodWrite {
			if params.Private {
				return nil, os.WriteFile(params.Path, params.Data, 0o600)
			}
			return nil, m.local.WriteFile(ctx, params.Path, params.Data)
		}
		return nil, m.local.AppendFile(ctx, params.Path, params.Data)
	case MethodStat:
		var params PathParams
		if err := decode(req.Params, &params); err != nil {
			return nil, err
		}
		return m.local.FileInfo(ctx, params.Path)
	case MethodList:
		var params PathParams
		if err := decode(req.Params, &params); err != nil {
			return nil, err
		}
		return m.local.ListDir(ctx, params.Path)
	case MethodCanonical:
		var params PathParams
		if err := decode(req.Params, &params); err != nil {
			return nil, err
		}
		path, err := m.local.CanonicalPath(ctx, params.Path)
		return PathResult{Path: path}, err
	case MethodText:
		var params PathParams
		if err := decode(req.Params, &params); err != nil {
			return nil, err
		}
		text, err := m.local.ReadTextFile(ctx, params.Path)
		return TextResult{Text: text}, err
	case MethodMakeDir:
		var params MakeDirParams
		if err := decode(req.Params, &params); err != nil {
			return nil, err
		}
		return nil, m.local.CreateDir(ctx, params.Path, &env.CreateDirOptions{Recursive: params.Recursive})
	case MethodRemove:
		var params RemoveParams
		if err := decode(req.Params, &params); err != nil {
			return nil, err
		}
		return nil, m.local.Remove(ctx, params.Path, &env.RemoveOptions{Recursive: params.Recursive, Force: params.Force})
	case MethodRename:
		var params RenameParams
		if err := decode(req.Params, &params); err != nil {
			return nil, err
		}
		return nil, m.local.RenameFile(ctx, params.Path, params.Dest)
	case MethodTruncate:
		var params TruncateParams
		if err := decode(req.Params, &params); err != nil {
			return nil, err
		}
		return nil, m.local.TruncateFile(ctx, params.Path, params.Size)
	case MethodFlush:
		var params PathParams
		if err := decode(req.Params, &params); err != nil {
			return nil, err
		}
		return nil, m.local.FlushFile(ctx, params.Path)
	case MethodFlushDir:
		var params PathParams
		if err := decode(req.Params, &params); err != nil {
			return nil, err
		}
		return nil, m.local.FlushDir(ctx, params.Path)
	case MethodTempDir:
		var params TempDirParams
		if err := decode(req.Params, &params); err != nil {
			return nil, err
		}
		dir, err := m.local.CreateTempDir(ctx, params.Prefix)
		return PathResult{Path: dir}, err
	case MethodTempFile:
		var params TempFileParams
		if err := decode(req.Params, &params); err != nil {
			return nil, err
		}
		file, err := m.local.CreateTempFile(ctx, &env.CreateTempFileOptions{Prefix: value(params.Prefix), Suffix: value(params.Suffix)})
		return PathResult{Path: file}, err
	default:
		return nil, errProtocol
	}
}

// machineError turns an execution error into a JSON-RPC error that names its code.
func machineError(ctx context.Context, err error) *jsonrpc2.Error {
	if errors.Is(err, errProtocol) {
		return &jsonrpc2.Error{Code: jsonrpc2.CodeMethodNotFound, Message: err.Error()}
	}
	detail := Failure{Code: string(env.FileErrorUnknown)}
	if errors.Is(ctx.Err(), context.Canceled) {
		detail = Failure{Code: "canceled"}
	} else if failure, ok := errors.AsType[*env.FileError](err); ok {
		detail = Failure{Code: string(failure.Code), Path: failure.Path}
	}
	rpcErr := &jsonrpc2.Error{Code: CodeExecutionError, Message: err.Error()}
	rpcErr.SetError(detail)
	return rpcErr
}

func value[T any](pointer *T) T {
	var zero T
	if pointer == nil {
		return zero
	}
	return *pointer
}

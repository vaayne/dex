package dexoar

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/cliproc"
)

const (
	defaultGracefulShutdown = 5 * time.Second
	defaultKillTimeout      = 2 * time.Second
	stdoutDrainGrace        = 250 * time.Millisecond
)

// Config configures a dex-oar daemon process.
type Config struct {
	NodePath         string
	SearchDirs       []string
	Env              []string
	Cwd              string
	CacheDir         string
	ScriptPath       string
	GracefulShutdown time.Duration
	KillTimeout      time.Duration
	IdleTimeout      time.Duration
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcEnvelope struct {
	ID     *int64         `json:"id,omitempty"`
	Method string         `json:"method,omitempty"`
	Params jsontext.Value `json:"params,omitempty"`
	Result jsontext.Value `json:"result,omitempty"`
	Error  *RPCError      `json:"error,omitempty"`
}

type rpcReply struct {
	result jsontext.Value
	err    error
}

// Client manages one running dex-oar Node process and multiplexes JSON-RPC 2.0 requests over stdio.
type Client struct {
	cmd              *exec.Cmd
	pgid             int
	stdin            *os.File
	stdout           *os.File
	stderr           *cliproc.StderrTail
	gracefulShutdown time.Duration
	killTimeout      time.Duration

	nextID         atomic.Int64
	inFlight       atomic.Int64
	activeSessions atomic.Int64
	openHandles    sync.Map // handleID -> struct{}; guards activeSessions decrements.
	lastActivity   atomic.Int64
	closing        atomic.Bool

	writeMu sync.Mutex

	pendingMu sync.Mutex
	pending   map[int64]chan rpcReply

	listenersMu sync.RWMutex
	listeners   map[string]func(SessionEvent)

	waitDone chan struct{}
	readDone chan struct{}
	done     chan struct{}

	errMu   sync.Mutex
	waitErr error
	exitErr error

	closeOnce sync.Once
}

// Start resolves Node.js (>= 24), extracts the embedded bundle if ScriptPath is empty,
// and launches the dex-oar daemon in its own process group.
func Start(ctx context.Context, cfg Config) (*Client, error) {
	nodeProgram, _, err := ResolveNode(ctx, cfg.NodePath, cfg.SearchDirs)
	if err != nil {
		return nil, err
	}
	scriptPath := cfg.ScriptPath
	if scriptPath == "" {
		scriptPath, err = Extract(cfg.CacheDir)
		if err != nil {
			return nil, err
		}
	}

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("create dex-oar stdin pipe: %w", err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		return nil, fmt.Errorf("create dex-oar stdout pipe: %w", err)
	}

	stderr := new(cliproc.StderrTail)
	cmd := exec.CommandContext(context.WithoutCancel(ctx), nodeProgram, scriptPath) //nolint:gosec // Node binary and script path are validated or embedded.
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = stderr
	cmd.Dir = cfg.Cwd
	if len(cfg.Env) > 0 {
		cmd.Env = cfg.Env
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return nil, fmt.Errorf("start dex-oar: %w", err)
	}
	_ = stdinR.Close()
	_ = stdoutW.Close()

	c := &Client{
		cmd:              cmd,
		pgid:             cmd.Process.Pid,
		stdin:            stdinW,
		stdout:           stdoutR,
		stderr:           stderr,
		gracefulShutdown: cmp.Or(cfg.GracefulShutdown, defaultGracefulShutdown),
		killTimeout:      cmp.Or(cfg.KillTimeout, defaultKillTimeout),
		pending:          make(map[int64]chan rpcReply),
		listeners:        make(map[string]func(SessionEvent)),
		waitDone:         make(chan struct{}),
		readDone:         make(chan struct{}),
		done:             make(chan struct{}),
	}
	c.touch()
	go c.waitLoop()
	go c.readLoop()
	return c, nil
}

func (c *Client) touch() {
	c.lastActivity.Store(time.Now().UnixNano())
}

func (c *Client) isIdle(timeout time.Duration) bool {
	if c.activeSessions.Load() > 0 || c.inFlight.Load() > 0 {
		return false
	}
	last := time.Unix(0, c.lastActivity.Load())
	return time.Since(last) >= timeout
}

func (c *Client) waitLoop() {
	err := c.cmd.Wait()
	c.errMu.Lock()
	c.waitErr = err
	c.errMu.Unlock()
	close(c.waitDone)

	// Guard against stray grandchild processes inheriting stdout and blocking readLoop.
	drain := time.AfterFunc(stdoutDrainGrace, func() {
		select {
		case <-c.readDone:
		default:
			_ = c.stdout.Close()
		}
	})
	<-c.readDone
	drain.Stop()

	finalErr := c.buildExitErr()
	c.errMu.Lock()
	c.exitErr = finalErr
	c.errMu.Unlock()
	c.failPending(finalErr)
	close(c.done)
}

func (c *Client) readLoop() {
	defer close(c.readDone)
	reader := bufio.NewReaderSize(c.stdout, 64<<10)
	for {
		line, readErr := reader.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			c.handleLine(trimmed)
		}
		if readErr != nil {
			if !c.closing.Load() {
				// Allow waitLoop to capture the exit code and stderr before failing callers.
				select {
				case <-c.waitDone:
				case <-time.After(500 * time.Millisecond):
				}
			}
			c.failPending(c.buildExitErr())
			return
		}
	}
}

func (c *Client) handleLine(line []byte) {
	var env rpcEnvelope
	if err := json.Unmarshal(line, &env); err != nil {
		return
	}
	if env.ID != nil {
		c.pendingMu.Lock()
		ch, ok := c.pending[*env.ID]
		delete(c.pending, *env.ID)
		c.pendingMu.Unlock()
		if !ok {
			return
		}
		if env.Error != nil {
			ch <- rpcReply{err: env.Error}
			return
		}
		ch <- rpcReply{result: env.Result}
		return
	}
	if env.Method == "session.event" && len(env.Params) > 0 {
		var event SessionEvent
		if err := json.Unmarshal(env.Params, &event); err != nil || event.HandleID == "" {
			return
		}
		c.touch()
		c.listenersMu.RLock()
		fn := c.listeners[event.HandleID]
		c.listenersMu.RUnlock()
		if fn != nil {
			fn(event)
		}
	}
}

func (c *Client) buildExitErr() error {
	if c.closing.Load() {
		return ErrClosed
	}
	c.errMu.Lock()
	waitErr := c.waitErr
	c.errMu.Unlock()
	tail := strings.TrimSpace(c.stderr.String())
	switch {
	case waitErr != nil && tail != "":
		return fmt.Errorf("dex-oar exited: %w: %s", waitErr, tail)
	case waitErr != nil:
		return fmt.Errorf("dex-oar exited: %w", waitErr)
	case tail != "":
		return fmt.Errorf("dex-oar exited unexpectedly: %s", tail)
	default:
		return errors.New("dex-oar exited unexpectedly")
	}
}

func (c *Client) failPending(err error) {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	for id, ch := range c.pending {
		ch <- rpcReply{err: err}
		delete(c.pending, id)
	}
}

// Call invokes a JSON-RPC 2.0 method and unmarshals its result into out when non-nil.
func (c *Client) Call(ctx context.Context, method string, params, out any) error {
	c.inFlight.Add(1)
	c.touch()
	defer func() {
		c.inFlight.Add(-1)
		c.touch()
	}()

	if err := ctx.Err(); err != nil {
		return err
	}
	id := c.nextID.Add(1)
	reqBytes, err := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return fmt.Errorf("marshal %s request: %w", method, err)
	}
	reqBytes = append(reqBytes, '\n')

	ch := make(chan rpcReply, 1)
	c.pendingMu.Lock()
	if c.closing.Load() {
		c.pendingMu.Unlock()
		return ErrClosed
	}
	select {
	case <-c.done:
		c.pendingMu.Unlock()
		return cmp.Or(c.Err(), ErrClosed)
	default:
	}
	c.pending[id] = ch
	c.pendingMu.Unlock()

	removePending := func() {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
	}

	c.writeMu.Lock()
	if err := ctx.Err(); err != nil {
		c.writeMu.Unlock()
		removePending()
		return err
	}
	// A stalled daemon must not hold the shared writer indefinitely.
	deadline := time.Now().Add(30 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = c.stdin.SetWriteDeadline(deadline)
	n, writeErr := c.stdin.Write(reqBytes)
	partial := n > 0 && n < len(reqBytes)
	if partial {
		// A later request cannot follow a partial JSON line.
		_ = c.stdin.Close()
	}
	if errors.Is(writeErr, os.ErrDeadlineExceeded) {
		writeErr = errors.Join(context.DeadlineExceeded, writeErr)
	}
	c.writeMu.Unlock()
	if partial {
		go func() { _ = c.Close() }()
	}
	if errors.Is(writeErr, context.DeadlineExceeded) {
		removePending()
		return writeErr
	}
	if writeErr != nil {
		removePending()
		if c.closing.Load() {
			return ErrClosed
		}
		// Give waitLoop a moment to observe exit and attach stderr context.
		select {
		case <-c.done:
			return cmp.Or(c.Err(), fmt.Errorf("write %s request: %w", method, writeErr))
		case <-time.After(100 * time.Millisecond):
			return fmt.Errorf("write %s request: %w", method, writeErr)
		}
	}

	select {
	case reply := <-ch:
		return decodeRPCReply(method, reply, out)
	case <-ctx.Done():
		removePending()
		return ctx.Err()
	case <-c.done:
		select {
		case reply := <-ch:
			return decodeRPCReply(method, reply, out)
		default:
			removePending()
			return cmp.Or(c.Err(), ErrClosed)
		}
	}
}

func decodeRPCReply(method string, reply rpcReply, out any) error {
	if reply.err != nil {
		return reply.err
	}
	if out == nil || len(reply.result) == 0 {
		return nil
	}
	if err := json.Unmarshal(reply.result, out); err != nil {
		return fmt.Errorf("decode %s result: %w", method, err)
	}
	return nil
}

// API returns a typed API wrapper backed by this client.
func (c *Client) API() *API {
	return NewAPI(c)
}

// Subscribe registers an event listener for handleID and returns a function that removes it.
func (c *Client) Subscribe(handleID string, onEvent func(SessionEvent)) func() {
	c.listenersMu.Lock()
	c.listeners[handleID] = onEvent
	c.listenersMu.Unlock()
	return func() {
		c.listenersMu.Lock()
		delete(c.listeners, handleID)
		c.listenersMu.Unlock()
	}
}

// OpenSession opens a runtime session. If onEvent is non-nil, it is registered under
// the pre-assigned HandleID before sending session.open so early events are not missed.
func (c *Client) OpenSession(ctx context.Context, params OpenParams, onEvent func(SessionEvent)) (OpenResult, error) {
	if params.HandleID == "" {
		params.HandleID = uuid.NewV4().String()
	}
	handleID := params.HandleID
	var unsub func()
	if onEvent != nil {
		unsub = c.Subscribe(handleID, onEvent)
	}
	c.openHandles.Store(handleID, struct{}{})
	c.activeSessions.Add(1)

	var res OpenResult
	if err := c.Call(ctx, "session.open", params, &res); err != nil {
		if _, loaded := c.openHandles.LoadAndDelete(handleID); loaded {
			c.activeSessions.Add(-1)
		}
		if unsub != nil {
			unsub()
		}
		return OpenResult{}, err
	}
	return res, nil
}

// CloseSession closes an open session and removes its event listener.
func (c *Client) CloseSession(ctx context.Context, handleID string) error {
	defer func() {
		c.listenersMu.Lock()
		delete(c.listeners, handleID)
		c.listenersMu.Unlock()
		if _, loaded := c.openHandles.LoadAndDelete(handleID); loaded {
			if c.activeSessions.Add(-1) < 0 {
				c.activeSessions.Store(0)
			}
		}
	}()
	return c.Call(ctx, "session.close", handleParams{HandleID: handleID}, nil)
}

// Close stops the daemon gracefully via stdin EOF, escalating to SIGTERM and SIGKILL
// on the process group if it does not exit in time. Close is idempotent.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		c.closing.Store(true)
		c.failPending(ErrClosed)
		_ = c.stdin.Close()

		timer := time.NewTimer(c.gracefulShutdown)
		select {
		case <-c.waitDone:
			timer.Stop()
		case <-timer.C:
			_ = c.cmd.Process.Signal(syscall.SIGTERM)
			killTimer := time.NewTimer(c.killTimeout)
			select {
			case <-c.waitDone:
				killTimer.Stop()
			case <-killTimer.C:
				_ = syscall.Kill(-c.pgid, syscall.SIGKILL)
				<-c.waitDone
			}
		}

		_ = c.stdout.Close()
		<-c.done
		_ = cliproc.WaitGroupExit(c.pgid)
	})
	return nil
}

// Done returns a channel that closes when the daemon process and reader have exited.
func (c *Client) Done() <-chan struct{} {
	return c.done
}

// Err returns the daemon exit error after Done is closed, or nil while running.
func (c *Client) Err() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	return c.exitErr
}

// Pgid returns the process group ID of the daemon process.
func (c *Client) Pgid() int {
	return c.pgid
}

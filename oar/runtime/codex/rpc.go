package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/vaayne/dex/oar/cli"
	"github.com/vaayne/dex/oar/runtime"
)

type codexRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *codexRPCError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("codex app-server error %d", e.Code)
}

type codexNotification struct {
	Method string
	Params json.RawMessage
}

// codexRPCSession owns one short-lived `codex app-server` process used by the
// installation, model, account and login commands. One turn runs through a
// separate streaming client in codex_appserver.go.
type codexRPCSession struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	writer  *bufio.Writer
	stderr  *lockedBuffer
	writeMu sync.Mutex

	mu            sync.Mutex
	pending       map[int]chan json.RawMessage
	nextID        int
	notifications chan codexNotification

	readDone chan struct{}
	readErr  error

	done      chan struct{}
	waitErr   error
	exitCode  int
	stopKill  func() bool
	closeOnce sync.Once
}

func startCodexRPC(ctx context.Context, codexPath, cwd string, env []string, configArgs []string) (*codexRPCSession, error) {
	args := []string{"app-server"}
	args = append(args, configArgs...)
	args = append(args, "--listen", "stdio://")
	cmd := exec.CommandContext(ctx, codexPath, args...) // #nosec G204 -- codexPath is the resolved fixed codex executable.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Dir = cwd
	if env != nil {
		cmd.Env = env
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	stderr := &lockedBuffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		if errors.Is(err, exec.ErrNotFound) {
			return nil, runtime.ErrNotFound
		}
		return nil, err
	}
	s := &codexRPCSession{
		cmd: cmd, stdin: stdin, stdout: stdout, writer: bufio.NewWriter(stdin), stderr: stderr,
		pending: map[int]chan json.RawMessage{}, notifications: make(chan codexNotification, 128),
		readDone: make(chan struct{}), done: make(chan struct{}),
	}
	s.stopKill = context.AfterFunc(ctx, s.kill)
	go s.readLoop()
	go func() {
		err := cmd.Wait()
		if err != nil {
			if ee, ok := errors.AsType[*exec.ExitError](err); ok {
				s.exitCode = ee.ExitCode()
			} else {
				s.exitCode = 1
			}
		}
		s.waitErr = err
		close(s.done)
	}()
	return s, nil
}

func (s *codexRPCSession) writeMessage(message any) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.writer.Write(append(data, '\n')); err != nil {
		return err
	}
	return s.writer.Flush()
}

func (s *codexRPCSession) notify(method string, params any) error {
	message := map[string]any{"method": method}
	if params != nil {
		message["params"] = params
	}
	return s.writeMessage(message)
}

func (s *codexRPCSession) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	s.mu.Lock()
	s.nextID++
	id := s.nextID
	ch := make(chan json.RawMessage, 1)
	s.pending[id] = ch
	s.mu.Unlock()
	message := map[string]any{"id": id, "method": method}
	if params != nil {
		message["params"] = params
	}
	if err := s.writeMessage(message); err != nil {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return nil, err
	}
	select {
	case raw := <-ch:
		var envelope struct {
			Result json.RawMessage `json:"result"`
			Error  *codexRPCError  `json:"error"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return nil, err
		}
		if envelope.Error != nil {
			return nil, envelope.Error
		}
		return envelope.Result, nil
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	case <-s.done:
		return nil, s.exitError()
	case <-s.readDone:
		select {
		case raw := <-ch:
			var envelope struct {
				Result json.RawMessage `json:"result"`
				Error  *codexRPCError  `json:"error"`
			}
			if err := json.Unmarshal(raw, &envelope); err != nil {
				return nil, err
			}
			if envelope.Error != nil {
				return nil, envelope.Error
			}
			return envelope.Result, nil
		default:
		}
		if s.readErr != nil {
			return nil, s.readErr
		}
		return nil, s.exitError()
	}
}

func (s *codexRPCSession) exitError() error {
	detail := ""
	if s.stderr != nil {
		detail = trimErrorDetail(s.stderr.String())
	}
	if s.waitErr != nil {
		if detail != "" {
			return fmt.Errorf("codex app-server exited: %s", detail)
		}
		return fmt.Errorf("codex app-server exited: %w", s.waitErr)
	}
	if detail != "" {
		return fmt.Errorf("codex app-server exited: %s", detail)
	}
	return errors.New("codex app-server exited")
}

func trimErrorDetail(text string) string {
	text = sanitizeSingleLine(text)
	const limit = 240
	if len(text) > limit {
		text = text[len(text)-limit:]
	}
	return text
}

func sanitizeSingleLine(text string) string {
	out := make([]rune, 0, min(len(text), 240))
	space := false
	for _, r := range text {
		if r == '\r' || r == '\n' || r == '\t' || r == ' ' {
			if len(out) > 0 {
				space = true
			}
			continue
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		if space {
			out = append(out, ' ')
			space = false
		}
		out = append(out, r)
	}
	return string(out)
}

func (s *codexRPCSession) readLoop() {
	defer close(s.readDone)
	scanner := bufio.NewScanner(s.stdout)
	scanner.Buffer(make([]byte, 4096), 32<<20)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(line, &message) != nil {
			continue
		}
		if message.Method != "" {
			if len(message.ID) > 0 {
				var id any
				if json.Unmarshal(message.ID, &id) == nil {
					_ = s.writeMessage(map[string]any{"id": id, "result": map[string]any{}})
				}
				continue
			}
			params := message.Params
			if len(params) == 0 || string(params) == "null" {
				params = json.RawMessage("{}")
			}
			select {
			case s.notifications <- codexNotification{Method: message.Method, Params: params}:
			default:
			}
			continue
		}
		if len(message.ID) == 0 {
			continue
		}
		var id int
		if json.Unmarshal(message.ID, &id) != nil {
			continue
		}
		s.mu.Lock()
		ch := s.pending[id]
		delete(s.pending, id)
		s.mu.Unlock()
		if ch != nil {
			ch <- append(json.RawMessage(nil), line...)
		}
	}
	s.readErr = scanner.Err()
}

func (s *codexRPCSession) initialize(ctx context.Context, clientName string) error {
	if _, err := s.request(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": clientName, "version": "0.0.0"},
		"capabilities": map[string]any{"experimentalApi": true},
	}); err != nil {
		return err
	}
	return s.notify("initialized", map[string]any{})
}

func (s *codexRPCSession) kill() {
	if s.cmd != nil && s.cmd.Process != nil {
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
		_ = s.cmd.Process.Kill()
	}
	s.closeOnce.Do(func() {
		if s.stdin != nil {
			_ = s.stdin.Close()
		}
	})
	if s.stdout != nil {
		_ = s.stdout.Close()
	}
}

func (s *codexRPCSession) shutdown(graceful bool) {
	if s == nil {
		return
	}
	if s.stopKill != nil {
		defer s.stopKill()
	}
	if graceful {
		s.closeOnce.Do(func() { _ = s.stdin.Close() })
		select {
		case <-s.done:
		case <-time.After(2 * time.Second):
			s.kill()
		}
	} else {
		s.kill()
	}
	select {
	case <-s.done:
	case <-time.After(2 * time.Second):
		s.kill()
		<-s.done
	}
	if s.cmd != nil && s.cmd.Process != nil {
		cli.WaitGroupExit(s.cmd.Process.Pid)
	}
}

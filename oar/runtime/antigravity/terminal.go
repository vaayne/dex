package antigravity

import (
	"bytes"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"uuid"

	"github.com/vaayne/dex/oar/cli"
	"github.com/vaayne/dex/oar/internal/jsonx"
)

const (
	defaultTerminalOutputLimit = 4 << 20
	maxTerminalOutputLimit     = 16 << 20
)

type terminalRPCError struct{ message string }

type terminalExitStatus struct {
	ExitCode *int   `json:"exitCode"`
	Signal   string `json:"signal"`
}

type terminalState struct {
	id        string
	sessionID string
	cmd       *exec.Cmd
	mu        sync.Mutex
	output    []byte
	truncated bool
	limit     int
	done      chan struct{}
	status    *terminalExitStatus
}

func tailAtCharacterBoundary(data []byte, limit int) []byte {
	if len(data) <= limit {
		return bytes.Clone(data)
	}
	start := len(data) - limit
	for start < len(data) && data[start]&0xC0 == 0x80 {
		start++
	}
	return bytes.Clone(data[start:])
}

func (s *terminalState) appendOutput(data []byte) {
	if len(data) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	combined := append(slices.Clone(s.output), data...)
	if len(combined) > s.limit {
		s.truncated = true
		combined = tailAtCharacterBoundary(combined, s.limit)
	}
	s.output = combined
}

func (s *terminalState) stop() {
	if s.cmd == nil || s.cmd.Process == nil {
		return
	}
	select {
	case <-s.done:
		return
	default:
	}
	_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGTERM)
	select {
	case <-s.done:
	case <-time.After(2 * time.Second):
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
		_ = s.cmd.Process.Kill()
		<-s.done
	}
}

func (c *acpClient) terminalCreate(params json.RawMessage) any {
	raw := jsonx.DecodeParams(params)
	sessionID := jsonx.String(raw["sessionId"])
	command := jsonx.String(raw["command"])
	if command == "" {
		return &terminalRPCError{message: "ACP terminal request requires command"}
	}
	cwd := jsonx.String(raw["cwd"])
	if cwd == "" {
		cwd = c.cwd
	}
	if !filepath.IsAbs(cwd) {
		return &terminalRPCError{message: "ACP terminal cwd must be an absolute path"}
	}
	args := make([]string, 0)
	if list, ok := raw["args"].([]any); ok {
		for _, item := range list {
			value, _ := item.(string)
			args = append(args, value)
		}
	}
	env := append([]string(nil), c.env...)
	if list, ok := raw["env"].([]any); ok {
		for _, item := range list {
			entry := jsonx.Map(item)
			name := jsonx.String(entry["name"])
			if name != "" {
				env = withEnv(env, name, jsonx.String(entry["value"]))
			}
		}
	}
	limit := defaultTerminalOutputLimit
	if n, ok := asNumber(raw["outputByteLimit"]); ok {
		if n < 0 {
			return &terminalRPCError{message: "ACP terminal outputByteLimit must be finite and nonnegative"}
		}
		limit = min(int(n), maxTerminalOutputLimit)
	}
	program := command
	if !strings.ContainsAny(command, `/\`) {
		path, err := cli.LookupExecutable(command, env)
		if err != nil {
			return &terminalRPCError{message: "Failed to create ACP terminal"}
		}
		program = path
	}
	cmd := exec.CommandContext(c.ctx, program, args...) // #nosec G204 -- command is the ACP agent's requested terminal command.
	cmd.Dir = cwd
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return &terminalRPCError{message: "Failed to create ACP terminal"}
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return &terminalRPCError{message: "Failed to create ACP terminal"}
	}
	if err := cmd.Start(); err != nil {
		return &terminalRPCError{message: "Failed to create ACP terminal"}
	}
	id := uuid.NewV4().String()
	state := &terminalState{id: id, sessionID: sessionID, cmd: cmd, limit: limit, done: make(chan struct{})}
	c.terminalMu.Lock()
	c.terminals[id] = state
	c.terminalMu.Unlock()
	go func() {
		var wg sync.WaitGroup
		wg.Go(func() { copyTerminalOutput(state, stdout) })
		wg.Go(func() { copyTerminalOutput(state, stderr) })
		wg.Wait()
		err := cmd.Wait()
		status := &terminalExitStatus{}
		if err != nil {
			if ee, ok := errors.AsType[*exec.ExitError](err); ok {
				code := ee.ExitCode()
				status.ExitCode = &code
				if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
					status.Signal = ws.Signal().String()
				}
			} else {
				code := 1
				status.ExitCode = &code
			}
		} else {
			code := 0
			status.ExitCode = &code
		}
		state.mu.Lock()
		state.status = status
		state.mu.Unlock()
		close(state.done)
	}()
	return map[string]any{"terminalId": id}
}

func copyTerminalOutput(state *terminalState, reader interface{ Read([]byte) (int, error) }) {
	buffer := make([]byte, 32*1024)
	for {
		n, err := reader.Read(buffer)
		if n > 0 {
			state.appendOutput(buffer[:n])
		}
		if err != nil {
			return
		}
	}
}

func (c *acpClient) terminalFor(raw map[string]any) (*terminalState, *terminalRPCError) {
	id := jsonx.String(raw["terminalId"])
	sessionID := jsonx.String(raw["sessionId"])
	c.terminalMu.Lock()
	state := c.terminals[id]
	c.terminalMu.Unlock()
	if state == nil || state.sessionID != sessionID {
		return nil, &terminalRPCError{message: "Unknown ACP terminal: " + id}
	}
	return state, nil
}

func (c *acpClient) terminalOutput(raw map[string]any) any {
	state, rpcErr := c.terminalFor(raw)
	if rpcErr != nil {
		return rpcErr
	}
	state.mu.Lock()
	output := string(state.output)
	truncated := state.truncated
	status := state.status
	state.mu.Unlock()
	result := map[string]any{"output": output, "truncated": truncated}
	if status != nil {
		result["exitStatus"] = status
	}
	return result
}

func (c *acpClient) terminalWaitForExit(raw map[string]any) any {
	state, rpcErr := c.terminalFor(raw)
	if rpcErr != nil {
		return rpcErr
	}
	<-state.done
	state.mu.Lock()
	status := state.status
	state.mu.Unlock()
	if status == nil {
		return map[string]any{"exitCode": nil, "signal": ""}
	}
	result := map[string]any{"exitCode": status.ExitCode, "signal": status.Signal}
	return result
}

func (c *acpClient) terminalKill(raw map[string]any) any {
	state, rpcErr := c.terminalFor(raw)
	if rpcErr != nil {
		return rpcErr
	}
	select {
	case <-state.done:
	default:
		if state.cmd != nil && state.cmd.Process != nil {
			_ = syscall.Kill(-state.cmd.Process.Pid, syscall.SIGTERM)
		}
	}
	return map[string]any{}
}

func (c *acpClient) terminalRelease(raw map[string]any) any {
	state, rpcErr := c.terminalFor(raw)
	if rpcErr != nil {
		return rpcErr
	}
	c.terminalMu.Lock()
	delete(c.terminals, state.id)
	c.terminalMu.Unlock()
	state.stop()
	return map[string]any{}
}

func (c *acpClient) terminalDispose() {
	c.terminalMu.Lock()
	states := make([]*terminalState, 0, len(c.terminals))
	for id, state := range c.terminals {
		states = append(states, state)
		delete(c.terminals, id)
	}
	c.terminalMu.Unlock()
	for _, state := range states {
		state.stop()
	}
}

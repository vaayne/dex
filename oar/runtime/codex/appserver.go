package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"

	"github.com/vaayne/dex/oar/cli"
	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/internal/jsonx"
	"github.com/vaayne/dex/oar/runtime"
)

// ResumeRefused prefixes a thread/resume failure. The prompt was not
// submitted, so the caller can retry the turn in a fresh thread with history.
const ResumeRefused = "codex resume refused"

// RunSpec is the parsed OAR CLI `run` request used by the Go adaptors.
type RunSpec struct {
	Runtime          string
	Model            string
	Effort           string
	Resume           string
	MCPConfigPath    string
	InstructionsFile string
	Images           []string
	Prompt           string
}

// ParseRunArgs parses the OAR CLI run argument shape:
// run --json [--model M] [--effort E] [--resume ID] [--mcp-config FILE]
// [--append-system-prompt-file FILE] [--image FILE]... -- <runtime> <prompt>.
func ParseRunArgs(args []string) (RunSpec, error) {
	var spec RunSpec
	if len(args) == 0 || args[0] != "run" {
		return spec, errors.New("oar: run arguments must start with run")
	}
	i := 1
	jsonMode := false
	for i < len(args) {
		arg := args[i]
		if arg == "--" {
			i++
			break
		}
		value := func(name string) (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("oar: %s requires a value", name)
			}
			i++
			return args[i], nil
		}
		var err error
		switch arg {
		case "--json":
			jsonMode = true
		case "--model":
			spec.Model, err = value(arg)
		case "--effort":
			spec.Effort, err = value(arg)
		case "--resume":
			spec.Resume, err = value(arg)
		case "--mcp-config":
			spec.MCPConfigPath, err = value(arg)
		case "--append-system-prompt-file":
			spec.InstructionsFile, err = value(arg)
		case "--image":
			var path string
			path, err = value(arg)
			if err == nil {
				spec.Images = append(spec.Images, path)
			}
		default:
			return spec, fmt.Errorf("oar: unknown run flag %q", arg)
		}
		if err != nil {
			return spec, err
		}
		i++
	}
	if !jsonMode {
		return spec, errors.New("oar: only --json run output is supported")
	}
	if i >= len(args) {
		return spec, errors.New("oar: run requires a runtime and prompt after --")
	}
	spec.Runtime = args[i]
	i++
	if i < len(args) {
		spec.Prompt = strings.Join(args[i:], " ")
	}
	if spec.Runtime == "" {
		return spec, errors.New("oar: run runtime is required")
	}
	if spec.Prompt == "" && len(spec.Images) == 0 {
		return spec, errors.New("oar: run requires a prompt or images")
	}
	return spec, nil
}

// mcpServersConfig converts the engine's ACP-shaped MCP config list into
// codex's `mcp_servers` config table (runtimes/codex/open.ts codexMcpServersConfig).
func mcpServersConfig(list []map[string]any) (map[string]any, error) {
	if len(list) == 0 {
		return nil, nil
	}
	out := map[string]any{}
	for _, server := range list {
		name := jsonx.String(server["name"])
		if name == "" || strings.ContainsAny(name, " \t\x00") {
			return nil, fmt.Errorf("oar: codex MCP server name %q is invalid", name)
		}
		if transport := jsonx.String(server["type"]); transport == "http" {
			entry := map[string]any{"url": jsonx.String(server["url"]), "enabled": true}
			if headers := server["headers"]; headers != nil {
				entry["http_headers"] = headers
			}
			out[name] = entry
			continue
		}
		entry := map[string]any{"command": jsonx.String(server["command"]), "enabled": true}
		if args, ok := server["args"]; ok && args != nil {
			entry["args"] = args
		} else {
			entry["args"] = []any{}
		}
		if env, ok := server["env"]; ok && env != nil {
			entry["env"] = env
		}
		out[name] = entry
	}
	return out, nil
}

func (s RunSpec) threadConfig() (map[string]any, error) {
	config := map[string]any{}
	if s.Effort != "" {
		config["model_reasoning_effort"] = s.Effort
	}
	if s.MCPConfigPath != "" {
		data, err := os.ReadFile(s.MCPConfigPath)
		if err != nil {
			return nil, fmt.Errorf("oar: read mcp config: %w", err)
		}
		var list []map[string]any
		if err := json.Unmarshal(data, &list); err != nil {
			return nil, fmt.Errorf("oar: decode mcp config: %w", err)
		}
		servers, err := mcpServersConfig(list)
		if err != nil {
			return nil, err
		}
		if len(servers) > 0 {
			config["mcp_servers"] = servers
		}
	}
	if len(config) == 0 {
		return nil, nil
	}
	return config, nil
}

func (s RunSpec) instructions() (string, error) {
	if s.InstructionsFile == "" {
		return "", nil
	}
	data, err := os.ReadFile(s.InstructionsFile)
	if err != nil {
		return "", fmt.Errorf("oar: read instructions: %w", err)
	}
	return string(data), nil
}

// RunResult reports the provider process outcome.
type RunResult struct {
	ExitCode int
	Stderr   string
	Err      error
}

// AppRun is one running Go-driven `codex app-server` turn.
type AppRun struct {
	cmd       *exec.Cmd
	cancel    context.CancelFunc
	stderr    *lockedBuffer
	finished  chan struct{}
	mu        sync.Mutex
	result    RunResult
	hasResult bool
}

// PID returns the app-server process id.
func (r *AppRun) PID() int {
	if r.cmd == nil || r.cmd.Process == nil {
		return 0
	}
	return r.cmd.Process.Pid
}

// Kill terminates the app-server process group.
func (r *AppRun) Kill() {
	r.killGroup()
	r.cancel()
}

func (r *AppRun) killGroup() {
	select {
	case <-r.finished:
		return
	default:
	}
	if r.cmd == nil || r.cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-r.cmd.Process.Pid, syscall.SIGKILL); err != nil {
		_ = r.cmd.Process.Kill()
	}
}

// Wait waits for the run to finish or the wait context to expire.
func (r *AppRun) Wait(ctx context.Context) RunResult {
	select {
	case <-r.finished:
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.result
	case <-ctx.Done():
		r.Kill()
		return RunResult{ExitCode: 1, Stderr: r.stderr.String(), Err: ctx.Err()}
	}
}

// Finished closes when the app-server run has recorded its result.
func (r *AppRun) Finished() <-chan struct{} { return r.finished }

// Result returns the recorded run result (valid after Finished).
func (r *AppRun) Result() RunResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.result
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type codexAppClient struct {
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	writer   *bufio.Writer
	out      io.Writer
	stderr   *lockedBuffer
	state    *ProjectionState
	threadID string
	mu       sync.Mutex
	pending  map[int]chan json.RawMessage
	nextID   int
	turnDone chan struct{}
	turnOnce sync.Once
	turnFail string
	writeMu  sync.Mutex
	readDone chan struct{}
	readErr  error
}

// StartCodexAppServer launches `codex app-server` for one turn and relays its
// events as engine-compatible OAR JSONL into out. The returned run owns the
// process; callers Wait or Kill it.
func StartCodexAppServer(ctx context.Context, spec RunSpec, cwd string, env []string, out io.Writer) (*AppRun, error) {
	if spec.Runtime != "codex" {
		return nil, fmt.Errorf("oar: codex app-server cannot run runtime %q", spec.Runtime)
	}
	codexPath, err := cli.LookupExecutable("codex", env)
	if err != nil {
		return nil, fmt.Errorf("oar: codex executable unavailable: %w", runtime.ErrNotFound)
	}
	return startCodexAppServer(ctx, spec, cwd, env, out, codexPath)
}

func startCodexAppServer(ctx context.Context, spec RunSpec, cwd string, env []string, out io.Writer, codexPath string) (*AppRun, error) {
	config, err := spec.threadConfig()
	if err != nil {
		return nil, err
	}
	instructions, err := spec.instructions()
	if err != nil {
		return nil, err
	}
	runCtx, cancel := context.WithCancel(ctx)
	args := []string{"app-server", "-c", `sandbox_mode="danger-full-access"`, "--listen", "stdio://"}
	cmd := exec.CommandContext(context.WithoutCancel(runCtx), codexPath, args...) // #nosec G204 -- codexPath is the fixed LookPath result for codex
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if cwd != "" {
		cmd.Dir = cwd
	}
	if env != nil {
		cmd.Env = env
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stderr := &lockedBuffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		cancel()
		if errors.Is(err, exec.ErrNotFound) {
			return nil, runtime.ErrNotFound
		}
		return nil, err
	}
	client := &codexAppClient{
		cmd: cmd, stdin: stdin, writer: bufio.NewWriter(stdin), out: out, stderr: stderr,
		state: InitialProjection(""), pending: map[int]chan json.RawMessage{},
		turnDone: make(chan struct{}), readDone: make(chan struct{}),
	}
	go client.readLoop(stdout)
	run := &AppRun{cmd: cmd, cancel: cancel, stderr: stderr, finished: make(chan struct{})}
	stopKill := context.AfterFunc(runCtx, run.killGroup)
	go func() {
		turnErr := client.runTurn(runCtx, spec, cwd, config, instructions)
		_ = stdin.Close()
		waitErr := cmd.Wait()
		stopKill()
		exitCode := 0
		if waitErr != nil {
			if ee, ok := errors.AsType[*exec.ExitError](waitErr); ok {
				exitCode = ee.ExitCode()
			} else {
				exitCode = 1
			}
		}
		client.closeTurn(turnErr)
		if turnErr == nil && exitCode != 0 {
			turnErr = fmt.Errorf("codex app-server exited with status %d", exitCode)
		}
		cancel()
		run.mu.Lock()
		run.result = RunResult{ExitCode: exitCode, Stderr: stderr.String(), Err: turnErr}
		run.hasResult = true
		run.mu.Unlock()
		close(run.finished)
	}()
	return run, nil
}

func (c *codexAppClient) writeMessage(message map[string]any) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := c.writer.Write(append(data, '\n')); err != nil {
		return err
	}
	return c.writer.Flush()
}

func (c *codexAppClient) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan json.RawMessage, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	message := map[string]any{"id": id, "method": method}
	if params != nil {
		message["params"] = params
	}
	if err := c.writeMessage(message); err != nil {
		return nil, err
	}
	select {
	case raw := <-ch:
		var envelope struct {
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return nil, err
		}
		if envelope.Error != nil {
			return nil, errors.New(cmpOr(envelope.Error.Message, method+" failed"))
		}
		return envelope.Result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.readDone:
		return nil, errors.New("codex app-server exited before answering " + method)
	}
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (c *codexAppClient) readLoop(stdout io.Reader) {
	defer close(c.readDone)
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 4096), 32<<20)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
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
		if len(message.ID) > 0 && message.Method == "" {
			var id int
			if json.Unmarshal(message.ID, &id) == nil {
				c.mu.Lock()
				ch := c.pending[id]
				delete(c.pending, id)
				c.mu.Unlock()
				if ch != nil {
					ch <- append(json.RawMessage(nil), line...)
				}
			}
			continue
		}
		if message.Method != "" {
			if len(message.ID) > 0 {
				// Runtime→app server request: answer with an empty result so it cannot block.
				var id any
				if json.Unmarshal(message.ID, &id) == nil {
					_ = c.writeMessage(map[string]any{"id": id, "result": map[string]any{}})
				}
				continue
			}
			params := message.Params
			if len(params) == 0 || string(params) == "null" {
				params = json.RawMessage("{}")
			}
			c.handleNotification(message.Method, params)
		}
	}
	c.readErr = scanner.Err()
}

func (c *codexAppClient) handleNotification(method string, params json.RawMessage) {
	body := c.state.FoldNotification(method, params)
	// thread/started carries the thread id when notification params name it.
	if id := jsonx.String(jsonx.DecodeParams(params)["threadId"]); id != "" && c.threadID == "" {
		c.mu.Lock()
		if c.threadID == "" {
			c.threadID = id
			c.state.RootThreadID = id
		}
		c.mu.Unlock()
	}
	c.emitFrame(c.sessionID(), body)
	if method == "turn/completed" {
		outcome := ""
		for _, event := range body.Events {
			if event.Kind == "turn_ended" {
				outcome = contract.OutcomeString(event.Outcome)
				var turn contract.TurnOutcome
				if json.Unmarshal(event.Outcome, &turn) == nil && turn.Reason != "" && outcome != "completed" {
					c.turnFail = turn.Reason
				}
			}
		}
		if outcome != "completed" && c.turnFail == "" && outcome != "" {
			c.turnFail = outcome
		}
		c.turnOnce.Do(func() { close(c.turnDone) })
	}
}

func (c *codexAppClient) sessionID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.threadID
}

func (c *codexAppClient) emitFrame(sessionID string, body contract.FrameBody) {
	if body.Events == nil {
		body.Events = []contract.RuntimeEventBody{}
	}
	row := map[string]any{
		"kind":      "frame",
		"sessionId": sessionID,
		"agentPath": []string{},
		"body":      body,
	}
	data, err := json.Marshal(row)
	if err != nil {
		return
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, _ = c.out.Write(append(data, '\n'))
}

func (c *codexAppClient) closeTurn(err error) {
	c.turnOnce.Do(func() { close(c.turnDone) })
	if err != nil {
		c.mu.Lock()
		if c.turnFail == "" {
			c.turnFail = err.Error()
		}
		c.mu.Unlock()
	}
}

func (c *codexAppClient) runTurn(ctx context.Context, spec RunSpec, cwd string, config map[string]any, instructions string) error {
	if _, err := c.request(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "oar", "version": "0.0.0"},
		"capabilities": map[string]any{"experimentalApi": true},
	}); err != nil {
		return err
	}
	if err := c.writeMessage(map[string]any{"method": "initialized", "params": map[string]any{}}); err != nil {
		return err
	}
	params := map[string]any{"cwd": cwd, "approvalPolicy": "never"}
	if spec.Model != "" {
		params["model"] = spec.Model
	}
	if instructions != "" {
		params["developerInstructions"] = instructions
	}
	if len(config) > 0 {
		params["config"] = config
	}
	openMethod := "thread/start"
	if spec.Resume == "" {
		params["experimentalRawEvents"] = true
	} else {
		openMethod = "thread/resume"
		params["threadId"] = spec.Resume
		params["excludeTurns"] = true
	}
	opened, err := c.request(ctx, openMethod, params)
	if err != nil {
		if spec.Resume != "" {
			return fmt.Errorf("%s: %w", ResumeRefused, err)
		}
		return err
	}
	var openReply struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := json.Unmarshal(opened, &openReply); err != nil || openReply.Thread.ID == "" {
		return errors.New("codex " + openMethod + " returned no thread id")
	}
	c.mu.Lock()
	c.threadID = openReply.Thread.ID
	c.state.RootThreadID = openReply.Thread.ID
	c.mu.Unlock()
	// Emit a session frame before the turn starts so the engine saves the external id.
	c.emitFrame(c.threadID, contract.FrameBody{Type: "thread/opened", Native: opened, Events: []contract.RuntimeEventBody{}})

	input := make([]map[string]any, 0, len(spec.Images)+1)
	if spec.Prompt != "" {
		input = append(input, map[string]any{"type": "text", "text": spec.Prompt})
	}
	for _, image := range spec.Images {
		input = append(input, map[string]any{"type": "localImage", "path": image})
	}
	if _, err := c.request(ctx, "turn/start", map[string]any{"threadId": c.threadID, "input": input}); err != nil {
		return err
	}
	select {
	case <-c.turnDone:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.readDone:
		c.closeTurn(nil)
		if c.readErr != nil {
			return c.readErr
		}
		return errors.New(cmpOr(c.turnFail, "codex app-server exited before turn/completed"))
	}
	if c.turnFail != "" {
		return errors.New(c.turnFail)
	}
	return nil
}

// WriteCodexOutcome writes the engine's terminal outcome line for a finished turn.
func WriteCodexOutcome(out io.Writer, err error, stderr string) {
	outcome := map[string]any{"kind": "completed"}
	if err != nil {
		reason := err.Error()
		if reason == "" && stderr != "" {
			reason = strings.TrimSpace(stderr)
		}
		if reason == "" {
			reason = "codex app-server failed"
		}
		outcome = map[string]any{"kind": "failed", "reason": reason}
	}
	data, jsonErr := json.Marshal(map[string]any{"outcome": outcome})
	if jsonErr != nil {
		return
	}
	_, _ = out.Write(append(data, '\n'))
}

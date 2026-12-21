package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/vaayne/dex/oar/cli"
	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/internal/jsonx"
	"github.com/vaayne/dex/oar/session"
)

type acpRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *acpRPCError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("ACP error %d", e.Code)
}

type acpResponse struct {
	Result json.RawMessage
	Error  *acpRPCError
}

type configObservation struct {
	Seq     uint64
	Current any
	Update  map[string]any
}

type promptUpdate struct {
	Update     map[string]any
	ReceivedAt int64
}

type frameData struct {
	typ    string
	native json.RawMessage
	events []contract.EventBody
}

type acpClient struct {
	ctx     context.Context
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	writer  *bufio.Writer
	stderr  *lockedBuffer
	env     []string
	cwd     string
	writeMu sync.Mutex

	mu       sync.Mutex
	pending  map[int]chan acpResponse
	nextID   int
	readDone chan struct{}
	done     chan struct{}
	waitErr  error
	exitCode int
	readErr  error
	stopKill func() bool
	closed   bool

	emitMu        sync.Mutex
	out           io.Writer
	record        bool
	version       string
	sessionID     string
	session       *session.Session
	state         *ProjectionState
	pendingFrames []frameData

	configMu     sync.Mutex
	configSeq    uint64
	configLatest map[string]map[string]configObservation
	configSignal chan struct{}

	promptMu   sync.Mutex
	promptSeen []promptUpdate
	promptOn   bool

	terminalMu sync.Mutex
	terminals  map[string]*terminalState
}

func startACP(ctx context.Context, path, cwd string, env []string, out io.Writer, version string) (*acpClient, error) {
	args := append([]string{"acp", "--dangerously-skip-permissions", "--process-per-session"}, antigravityStateArgs(env)...)
	cmd := exec.CommandContext(context.WithoutCancel(ctx), path, args...) // #nosec G204 -- path is the resolved fixed agy executable.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Dir = cwd
	cmd.Env = antigravityEnvironment(env)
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
			return nil, errors.New("oar: agy executable unavailable: executable not found")
		}
		return nil, err
	}
	client := &acpClient{
		ctx: ctx, cmd: cmd, stdin: stdin, stdout: stdout, writer: bufio.NewWriter(stdin), stderr: stderr,
		env: append([]string(nil), env...), cwd: cwd, pending: map[int]chan acpResponse{},
		readDone: make(chan struct{}), done: make(chan struct{}),
		out: out, record: out != nil, version: version,
		state: NewProjectionState(), configLatest: map[string]map[string]configObservation{},
		configSignal: make(chan struct{}), terminals: map[string]*terminalState{},
	}
	client.stopKill = context.AfterFunc(ctx, client.kill)
	go client.readLoop(stdout)
	go func() {
		err := cmd.Wait()
		client.mu.Lock()
		if err != nil {
			if ee, ok := errors.AsType[*exec.ExitError](err); ok {
				client.exitCode = ee.ExitCode()
			} else {
				client.exitCode = 1
			}
		}
		client.waitErr = err
		client.mu.Unlock()
		close(client.done)
	}()
	return client, nil
}

func (c *acpClient) writeMessage(message map[string]any) error {
	if _, ok := message["jsonrpc"]; !ok {
		message["jsonrpc"] = "2.0"
	}
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.writer == nil {
		return errors.New("ACP process is closed")
	}
	if _, err := c.writer.Write(append(data, '\n')); err != nil {
		return err
	}
	return c.writer.Flush()
}

func (c *acpClient) notify(method string, params any) error {
	message := map[string]any{"method": method}
	if params != nil {
		message["params"] = params
	}
	return c.writeMessage(message)
}

func (c *acpClient) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan acpResponse, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	message := map[string]any{"id": id, "method": method}
	if params != nil {
		message["params"] = params
	}
	if err := c.writeMessage(message); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}
	select {
	case response := <-ch:
		if response.Error != nil {
			return nil, response.Error
		}
		return response.Result, nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, context.Cause(ctx)
	case <-c.readDone:
		select {
		case response := <-ch:
			if response.Error != nil {
				return nil, response.Error
			}
			return response.Result, nil
		default:
		}
		if c.readErr != nil {
			return nil, c.readErr
		}
		return nil, c.exitError()
	}
}

func (c *acpClient) exitError() error {
	c.mu.Lock()
	code, waitErr := c.exitCode, c.waitErr
	c.mu.Unlock()
	detail := ""
	if c.stderr != nil {
		detail = trimErrorDetail(c.stderr.String())
	}
	if code != 0 || waitErr != nil {
		if detail != "" {
			return fmt.Errorf("agy ACP process exited with code %d: %s", code, detail)
		}
		if waitErr != nil {
			return fmt.Errorf("agy ACP process exited with code %d: %w", code, waitErr)
		}
		return fmt.Errorf("agy ACP process exited with code %d", code)
	}
	if detail != "" {
		return fmt.Errorf("agy ACP process exited: %s", detail)
	}
	return errors.New("agy ACP process exited")
}

func (c *acpClient) readLoop(stdout io.Reader) {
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
			Result json.RawMessage `json:"result"`
			Error  *acpRPCError    `json:"error"`
		}
		if json.Unmarshal(line, &message) != nil {
			continue
		}
		if message.Method != "" {
			if len(message.ID) > 0 {
				go c.answerAppRequest(message.ID, message.Method, message.Params)
				continue
			}
			c.handleNotification(message.Method, message.Params)
			continue
		}
		if len(message.ID) == 0 {
			continue
		}
		var id int
		if json.Unmarshal(message.ID, &id) != nil {
			continue
		}
		c.mu.Lock()
		ch := c.pending[id]
		delete(c.pending, id)
		c.mu.Unlock()
		if ch != nil {
			ch <- acpResponse{Result: message.Result, Error: message.Error}
		}
	}
	c.readErr = scanner.Err()
}

func (c *acpClient) handleNotification(method string, params json.RawMessage) {
	if method == "session/update" {
		raw := jsonx.DecodeParams(params)
		sessionID := jsonx.String(raw["sessionId"])
		update := jsonx.Map(raw["update"])
		if update == nil {
			return
		}
		c.emitMu.Lock()
		root := c.sessionID
		c.emitMu.Unlock()
		if root != "" && sessionID != "" && sessionID != root {
			return
		}
		kind := jsonx.String(update["sessionUpdate"])
		if kind == "" {
			kind = method
		}
		if kind == "config_option_update" {
			c.observeConfigUpdate(sessionID, update)
		}
		events := c.state.ProjectSessionUpdate(update)
		c.emitFrame(kind, params, events)
		c.recordPromptUpdate(update)
		return
	}
	// Unknown extension notifications remain available verbatim.
	events := []contract.EventBody{}
	c.emitFrame(method, params, events)
}

func (c *acpClient) answerAppRequest(id json.RawMessage, method string, params json.RawMessage) {
	var result any
	raw := jsonx.DecodeParams(params)
	switch method {
	case "session/request_permission":
		result = answerPermission(raw)
	case "terminal/create":
		result = c.terminalCreate(params)
	case "terminal/output":
		result = c.terminalOutput(raw)
	case "terminal/wait_for_exit":
		result = c.terminalWaitForExit(raw)
	case "terminal/kill":
		result = c.terminalKill(raw)
	case "terminal/release":
		result = c.terminalRelease(raw)
	default:
		_ = c.writeMessage(map[string]any{
			"id": id, "error": map[string]any{"code": -32601, "message": "Method not found"},
		})
		return
	}
	if terminalErr, ok := result.(*terminalRPCError); ok {
		_ = c.writeMessage(map[string]any{
			"id": id, "error": map[string]any{"code": -32602, "message": terminalErr.message},
		})
		return
	}
	_ = c.writeMessage(map[string]any{"id": id, "result": result})
}

func answerPermission(params map[string]any) map[string]any {
	options, _ := params["options"].([]any)
	selected := ""
	for _, raw := range options {
		option := jsonx.Map(raw)
		if jsonx.String(option["kind"]) == "allow_always" {
			selected = jsonx.String(option["optionId"])
			if selected != "" {
				break
			}
		}
	}
	if selected == "" {
		for _, raw := range options {
			option := jsonx.Map(raw)
			if jsonx.String(option["kind"]) == "allow_once" {
				selected = jsonx.String(option["optionId"])
				if selected != "" {
					break
				}
			}
		}
	}
	if selected == "" {
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}
	}
	return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": selected}}
}

func (c *acpClient) observeConfigUpdate(sessionID string, update map[string]any) {
	options, _ := update["configOptions"].([]any)
	now := time.Now().UnixMilli()
	c.configMu.Lock()
	if c.configSignal != nil {
		close(c.configSignal)
	}
	c.configSignal = make(chan struct{})
	c.configSeq++
	seq := c.configSeq
	if c.configLatest[sessionID] == nil {
		c.configLatest[sessionID] = map[string]configObservation{}
	}
	for _, raw := range options {
		option := jsonx.Map(raw)
		id := jsonx.String(option["id"])
		if id == "" {
			continue
		}
		c.configLatest[sessionID][id] = configObservation{
			Seq: seq, Current: option["currentValue"], Update: update,
		}
	}
	c.configMu.Unlock()
	_ = now
}

func (c *acpClient) configSequence() uint64 {
	c.configMu.Lock()
	defer c.configMu.Unlock()
	return c.configSeq
}

func (c *acpClient) emitFrame(typeName string, native json.RawMessage, events []contract.EventBody) {
	if events == nil {
		events = []contract.EventBody{}
	}
	data := frameData{typ: typeName, native: bytes.Clone(native), events: events}
	c.emitMu.Lock()
	defer c.emitMu.Unlock()
	if c.session == nil {
		c.pendingFrames = append(c.pendingFrames, data)
		return
	}
	c.writeFrameLocked(data)
}

func (c *acpClient) emitValueFrame(typeName string, value any, events []contract.EventBody) {
	data, err := json.Marshal(value)
	if err != nil {
		return
	}
	c.emitFrame(typeName, data, events)
}

func (c *acpClient) writeFrameLocked(data frameData) {
	frame := c.session.AppendFrame("", data.typ, data.native, data.events...)
	if c.out == nil || !c.record {
		return
	}
	line, err := json.Marshal(frame)
	if err != nil {
		return
	}
	_, _ = c.out.Write(append(line, '\n'))
}

func (c *acpClient) setSessionID(sessionID string) {
	c.emitMu.Lock()
	c.sessionID = sessionID
	c.emitMu.Unlock()
}

func (c *acpClient) flushSession(version string) {
	c.emitMu.Lock()
	defer c.emitMu.Unlock()
	if c.session != nil || c.sessionID == "" {
		return
	}
	if version == "" {
		version = c.version
	}
	c.session = session.NewProviderSession(RuntimeID, c.sessionID, Declaration(version), SessionCapabilities())
	for _, data := range c.pendingFrames {
		c.writeFrameLocked(data)
	}
	c.pendingFrames = nil
}

func (c *acpClient) bindSession(sessionID string) {
	c.setSessionID(sessionID)
	c.flushSession("")
}

func (c *acpClient) recordPromptUpdate(update map[string]any) {
	c.promptMu.Lock()
	defer c.promptMu.Unlock()
	if !c.promptOn {
		return
	}
	c.promptSeen = append(c.promptSeen, promptUpdate{Update: update, ReceivedAt: time.Now().UnixMilli()})
}

func (c *acpClient) beginPrompt() {
	c.promptMu.Lock()
	c.promptSeen = nil
	c.promptOn = true
	c.promptMu.Unlock()
}

func (c *acpClient) endPrompt() []promptUpdate {
	c.promptMu.Lock()
	c.promptOn = false
	seen := c.promptSeen
	c.promptSeen = nil
	c.promptMu.Unlock()
	return seen
}

func (c *acpClient) closeProcess(graceful bool) {
	c.mu.Lock()
	already := c.closed
	c.closed = true
	c.mu.Unlock()
	if already {
		return
	}
	if c.stdin != nil {
		_ = c.stdin.Close()
	}
	if graceful {
		select {
		case <-c.done:
		case <-time.After(2 * time.Second):
			c.kill()
		}
	} else {
		c.kill()
	}
	select {
	case <-c.done:
	case <-time.After(2 * time.Second):
		c.kill()
		<-c.done
	}
	if c.cmd != nil && c.cmd.Process != nil {
		cli.WaitGroupExit(c.cmd.Process.Pid)
	}
	c.terminalDispose()
}

func (c *acpClient) kill() {
	if c.cmd != nil && c.cmd.Process != nil {
		_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
		_ = c.cmd.Process.Kill()
	}
	if c.stdin != nil {
		_ = c.stdin.Close()
	}
}

func (c *acpClient) pid() int {
	if c.cmd == nil || c.cmd.Process == nil {
		return 0
	}
	return c.cmd.Process.Pid
}

func (c *acpClient) setConfigOption(ctx context.Context, sessionID, configID, value string, confirm bool) (map[string]any, error) {
	var startSeq uint64
	if confirm {
		startSeq = c.configSequence()
	}
	raw, err := c.request(ctx, "session/set_config_option", map[string]any{
		"sessionId": sessionID, "configId": configID, "value": value,
	})
	if err != nil {
		return nil, err
	}
	response := jsonx.DecodeParams(raw)
	c.emitValueFrame("session/set_config_option", response, handshakeEvents(response))
	if !confirm {
		return response, nil
	}
	update, err := c.waitConfigConfirmed(ctx, sessionID, configID, value, startSeq)
	if err != nil {
		return nil, err
	}
	// A stale response still shows the old value; return the confirming update
	// to the caller when the native answer disagreed.
	answered := false
	for _, rawOption := range asAnySlice(response["configOptions"]) {
		option := jsonx.Map(rawOption)
		if jsonx.String(option["id"]) == configID && fmt.Sprint(option["currentValue"]) == value {
			answered = true
			break
		}
	}
	if !answered && update != nil {
		return update, nil
	}
	return response, nil
}

func (c *acpClient) waitConfigConfirmed(ctx context.Context, sessionID, configID, value string, startSeq uint64) (map[string]any, error) {
	for {
		c.configMu.Lock()
		signal := c.configSignal
		latest := map[string]configObservation{}
		maps.Copy(latest, c.configLatest[sessionID])
		c.configMu.Unlock()
		if obs, ok := latest[configID]; ok && obs.Seq > startSeq && fmt.Sprint(obs.Current) == value {
			return obs.Update, nil
		}
		select {
		case <-signal:
			continue
		case <-ctx.Done():
			if obs, ok := latest[configID]; ok && obs.Seq > startSeq && obs.Current != nil {
				message := fmt.Sprintf("ACP config_option_update left %s at %v although %s was requested", configID, obs.Current, value)
				if configID == "model" {
					if effort := effortFromFrame(obs.Update); effort != "" {
						message += " (native thought_level=" + effort + ")"
					}
				}
				return nil, &modelConfirmationError{message: message, requested: value, reported: fmt.Sprint(obs.Current)}
			}
			return nil, fmt.Errorf("ACP request session/set_config_option timed out after %s", time.Until(deadlineFromContext(ctx)).Round(time.Millisecond))
		case <-c.readDone:
			return nil, c.exitError()
		}
	}
}

type modelConfirmationError struct {
	message   string
	requested string
	reported  string
}

func (e *modelConfirmationError) Error() string { return e.message }

func deadlineFromContext(ctx context.Context) time.Time {
	if deadline, ok := ctx.Deadline(); ok {
		return deadline
	}
	return time.Now()
}

func asAnySlice(value any) []any {
	list, _ := value.([]any)
	if list == nil {
		return nil
	}
	return list
}

func effortFromFrame(frame map[string]any) string {
	for _, raw := range asAnySlice(frame["configOptions"]) {
		option := jsonx.Map(raw)
		if jsonx.String(option["category"]) == "thought_level" {
			return jsonx.String(option["currentValue"])
		}
	}
	return ""
}

func handshakeEvents(response map[string]any) []contract.EventBody {
	events := []contract.EventBody{}
	if model := acpReportedModel(response); model != "" {
		events = append(events, contract.EventBody{Kind: "model", Model: model})
	}
	events = append(events, acpEffortEvents(response)...)
	return events
}

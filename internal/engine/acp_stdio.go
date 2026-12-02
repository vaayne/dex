package engine

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

// AcpUnknownOutcome warns that a sent prompt may have changed the project.
const AcpUnknownOutcome = "ACP prompt outcome is unknown. Check the project before sending a new message."

const (
	acpLoginRequired  = "Log in to the CLI on the Dex host."
	acpUpgrade        = "The CLI must support ACP v2. Update the CLI or its ACP adapter."
	acpRevisedMessage = "Dex cannot show a revised CLI message"
)

var (
	errAcpTransport  = errors.New("ACP connection ended")
	errAcpPermission = errors.New("ACP permission denied")
	errAcpVersion    = errors.New("unsupported ACP protocol or capabilities")
)

// AcpBinding records a CLI session on one host, OS account, and project path.
type AcpBinding struct {
	ProviderID, Command, HostKey, Cwd, ExternalID string
	ModelID, ThinkingLevel, Mode                  string
	CreationStarted                               bool
	ProcessGroup                                  int
}

// PinAcpWorkspace prepares and pins the bot's workspace for a local CLI session.
func (a *Bots) PinAcpWorkspace(ctx context.Context, botID string) (AcpBinding, error) {
	cwd, err := filepath.Abs(filepath.Join(a.config.DataDir, "agents", botID, "workspace"))
	if err != nil {
		return AcpBinding{}, err
	}
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		return AcpBinding{}, err
	}
	return a.PinAcp(ctx, cwd)
}

// PinAcp identifies the host and canonical project path for a local CLI session.
func (a *Bots) PinAcp(ctx context.Context, cwd string) (AcpBinding, error) {
	if !filepath.IsAbs(cwd) {
		return AcpBinding{}, errors.Join(ErrInvalidInput, errors.New("an absolute local project directory is required"))
	}
	cwd, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return AcpBinding{}, errors.Join(ErrInvalidInput, err)
	}
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		return AcpBinding{}, errors.Join(ErrInvalidInput, errors.New("the local project directory is unavailable"), err)
	}
	if err := ctx.Err(); err != nil {
		return AcpBinding{}, err
	}
	id := acpMachineID()
	if err := ctx.Err(); err != nil {
		return AcpBinding{}, err
	}
	home, err := filepath.EvalSymlinks(a.config.Home)
	if id == "" || err != nil || !filepath.IsAbs(home) {
		return AcpBinding{}, errors.Join(ErrInvalidInput, errors.New("cannot identify this local ACP host and home"), err)
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{runtime.GOOS, id, strconv.Itoa(os.Getuid()), home}, "\x00")))
	return AcpBinding{HostKey: hex.EncodeToString(sum[:]), Cwd: cwd}, nil
}

// Use a process-wide timeout so a cancelled first caller cannot poison the cache.
var acpMachineID = sync.OnceValue(func() string {
	switch runtime.GOOS {
	case "linux":
		if raw, err := os.ReadFile("/etc/machine-id"); err == nil {
			return strings.TrimSpace(string(raw))
		}
	case "darwin":
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice")
		cmd.Env = []string{}
		if raw, err := cmd.Output(); err == nil {
			for line := range strings.SplitSeq(string(raw), "\n") {
				if key, value, ok := strings.Cut(strings.TrimSpace(line), " = "); ok && key == `"IOPlatformUUID"` {
					return strings.Trim(value, `"`)
				}
			}
		}
	}
	return ""
})

// AcpToolUpdate contains the tool fields supplied by one CLI notification.
type AcpToolUpdate struct {
	ID, Title, Name, Kind, Status string
	Input                         any
	Output                        *string // nil leaves the output unchanged.
}

// AcpStream receives updates in wire order on the prompt goroutine. Each callback is optional.
type AcpStream struct {
	OnText     func(delta string)
	OnThinking func(delta string)
	OnTool     func(update AcpToolUpdate)
	OnRevision func() // The CLI changed text that Dex already showed.
}

// PromptAcp runs one prompt in a new process. The caller claims the turn before
// calling PromptAcp. Creation and process records must be durable before use.
func (a *Bots) PromptAcp(ctx context.Context, binding AcpBinding, text string, stream AcpStream, setGroup func(context.Context, int, int) error, claimCreation func(context.Context) error, confirmCreation func(context.Context, string) error) (answer, failure string) {
	if binding.ExternalID == "" && binding.CreationStarted {
		return "", "ACP session creation was not confirmed. Start a new session."
	}
	pin, err := a.PinAcp(ctx, binding.Cwd)
	if err != nil || pin.Cwd != binding.Cwd || pin.HostKey != binding.HostKey {
		return "", "The original local ACP host, home, or project directory is unavailable."
	}
	if old := binding.ProcessGroup; old != 0 {
		if acpGroupExists(old) {
			return "", "The previous ACP process has not exited. Check the project and the original process before sending a new message."
		}
		if err := setGroup(ctx, old, 0); err != nil {
			return "", "Could not clear the previous ACP process record."
		}
	}
	path := a.Catalog.acpPath(binding.Cwd)
	program, err := findACPProgram(binding.Command, path)
	if err != nil {
		return "", "ACP executable not found. Check the CLI path on the Dex host."
	}
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(a.config.AcpTimeout, 30*time.Minute))
	defer cancel()
	cmd := exec.CommandContext(ctx, program, acpArgs(program)...) //nolint:gosec // Only an absolute executable selected by the owner or resolved on the host PATH.
	cmd.Dir = binding.Cwd
	cmd.Env = []string{"HOME=" + a.config.Home, "PATH=" + strings.Join(path, string(os.PathListSeparator))}
	for _, key := range []string{"TMPDIR", "USER", "LOGNAME", "LANG"} {
		if value := a.config.BaseEnv[key]; value != "" {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "", "Could not start the local ACP CLI."
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", "Could not start the local ACP CLI."
	}
	defer stdout.Close()
	cmd.Cancel = sync.OnceValue(func() error {
		// Close the pipes even if a descendant still holds the other ends.
		_ = stdin.Close()
		_ = stdout.Close()
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	})
	if err := cmd.Start(); err != nil {
		return "", "Could not start the local ACP CLI."
	}
	group := cmd.Process.Pid
	p := acpRPC{out: stdin, in: bufio.NewReader(stdout), cancel: cancel}
	saveOnEOF := false
	defer func() {
		var drained chan struct{}
		if saveOnEOF && ctx.Err() == nil {
			_ = stdin.Close()
			drained = make(chan struct{})
			go func() {
				defer close(drained)
				_, _ = io.Copy(io.Discard, p.in)
			}()
			// Give the CLI time to save on EOF. Keep the leader unreaped
			// until cleanup so the kernel cannot reuse its PID.
			grace := time.NewTimer(250 * time.Millisecond)
			select {
			case <-ctx.Done():
			case <-grace.C:
			}
			grace.Stop()
		}
		_ = cmd.Cancel()
		if drained != nil {
			<-drained
		}
		_ = cmd.Wait()
		if acpWaitGroupExit(group) {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_ = setGroup(cleanup, group, 0)
		}
	}()
	// A crash before this write leaves no process that saw an ACP request.
	if err := setGroup(ctx, 0, group); err != nil {
		return "", "Could not save the local ACP process record. No prompt was sent."
	}
	if err := p.initialize(); err != nil {
		return "", acpFailure(err, "The CLI did not initialize with ACP v2. Check the CLI and its login.")
	}
	params := map[string]any{"cwd": binding.Cwd, "mcpServers": []any{}}
	id := binding.ExternalID
	creating := id == ""
	nextID := 2
	var session acpSessionResult
	if creating {
		if err := claimCreation(ctx); err != nil {
			return "", "Could not reserve the ACP session."
		}
		if err := p.call(nextID, "session/new", params, &session, nil); err != nil || !session.validID() {
			if acpErrorCode(err) == -32000 {
				return "", acpLoginRequired + " Then start a new Dex Session."
			}
			return "", acpFailure(err, "ACP session creation was not confirmed. Start a new session.")
		}
		if err := confirmCreation(ctx, session.ID); err != nil {
			return "", "Could not save the ACP session. No prompt was sent."
		}
		id = session.ID
		nextID++
	}
	// A new session can report startup work after the creation response.
	// Resume supplies a state snapshot before its response, even without replay.
	params["sessionId"] = id
	var state string
	trackState := func(raw jsontext.Value) {
		if u := acpSessionUpdate(raw, id); u.Type == "state_update" {
			state = u.State
		}
	}
	var resumed acpSessionResult
	if err := p.call(nextID, "session/resume", params, &resumed, trackState); err != nil {
		if creating {
			saveOnEOF = true
			return "", acpFailure(err, "The CLI could not resume the new ACP session.") + " No prompt was sent."
		}
		if acpErrorCode(err) == -32002 {
			return "", "The CLI could not find the original ACP session. Start a new session."
		}
		return "", acpFailure(err, "The CLI could not resume the original ACP session. No replacement was created.")
	}
	if state != "idle" {
		saveOnEOF = creating
		return "", "The CLI session is not idle yet."
	}
	if resumed.ConfigOptions != nil {
		session.ConfigOptions = resumed.ConfigOptions
	}
	nextID++
	if err := applyAcpConfigOptions(p, &nextID, id, session.ConfigOptions, binding, trackState); err != nil {
		saveOnEOF = true // Let the CLI save the session even though no prompt ran.
		return "", acpFailure(err, "ACP could not apply the selected model or mode.")
	}
	if state != "idle" {
		saveOnEOF = true
		return "", "The CLI session is not idle yet."
	}
	if ctx.Err() != nil {
		return "", "The ACP request ended before Dex sent a prompt."
	}
	answer, failure, saveOnEOF = p.prompt(nextID, id, text, stream)
	return answer, failure
}

type acpSessionResult struct {
	ID            string            `json:"sessionId"`
	ConfigOptions []acpConfigOption `json:"configOptions"`
}

func (s acpSessionResult) validID() bool { return s.ID != "" && len(s.ID) <= 4096 }

type acpConfigOption struct {
	ID           string         `json:"configId"`
	Type         string         `json:"type"`
	Category     string         `json:"category"`
	CurrentValue jsontext.Value `json:"currentValue"`
	Options      []acpChoice    `json:"options"`
}

type acpChoice struct {
	Value       string      `json:"value"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	GroupID     string      `json:"groupId"`
	Options     []acpChoice `json:"options"`
}

func acpOption(options []acpConfigOption, category string) acpConfigOption {
	var fallback acpConfigOption
	for _, opt := range options {
		if opt.ID == "" || opt.Type != "select" {
			continue
		}
		if opt.Category == category {
			return opt
		}
		if opt.Category == "" && opt.ID == category {
			fallback = opt
		}
	}
	return fallback
}

func (opt acpConfigOption) choices(yield func(acpChoice) bool) {
	for _, choice := range opt.Options {
		if choice.GroupID != "" || choice.Options != nil {
			for _, grouped := range choice.Options {
				if grouped.Value != "" && !yield(grouped) {
					return
				}
			}
		} else if choice.Value != "" && !yield(choice) {
			return
		}
	}
}

func applyAcpConfigOptions(p acpRPC, nextID *int, sessionID string, configOptions []acpConfigOption, binding AcpBinding, trackState func(jsontext.Value)) error {
	for _, selection := range []struct{ category, value string }{
		{"model", binding.ModelID}, {"thought_level", binding.ThinkingLevel}, {"mode", binding.Mode},
	} {
		if selection.value == "" {
			continue
		}
		opt := acpOption(configOptions, selection.category)
		var current string
		if len(opt.CurrentValue) != 0 {
			if err := json.Unmarshal(opt.CurrentValue, &current); err != nil {
				return err
			}
		}
		if current == selection.value {
			continue
		}
		for choice := range opt.choices {
			if choice.Value != selection.value {
				continue
			}
			var result struct {
				ConfigOptions []acpConfigOption `json:"configOptions"`
			}
			err := p.call(*nextID, "session/set_config_option", map[string]any{
				"sessionId": sessionID, "configId": opt.ID, "type": "id", "value": selection.value,
			}, &result, trackState)
			if err != nil {
				return err
			}
			*nextID++
			// A model change can change the available values for other options.
			if result.ConfigOptions != nil {
				configOptions = result.ConfigOptions
			}
			break
		}
	}
	return nil
}

// Killed descendants can stay in the group until their new parent reaps them.
// Poll without sending another signal. Keep the record if the group stays.
func acpWaitGroupExit(group int) bool {
	if !acpGroupExists(group) {
		return true
	}
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-deadline.C:
			return !acpGroupExists(group)
		case <-poll.C:
			if !acpGroupExists(group) {
				return true
			}
		}
	}
}

func acpGroupExists(group int) bool {
	// A saved group may belong to another process after restart. Do not signal it.
	return !errors.Is(syscall.Kill(-group, 0), syscall.ESRCH)
}

func acpExecutablePath(path, cwd string) []string {
	var dirs []string
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		dir = filepath.Clean(dir)
		if cwd != "" {
			if resolved, _ := filepath.EvalSymlinks(dir); dir == cwd || resolved == cwd {
				continue
			}
		}
		dirs = append(dirs, dir)
	}
	return dirs
}

func acpArgs(program string) []string {
	switch filepath.Base(program) {
	case "agy":
		return []string{"acp", "--disable-telemetry", "--cli_log_file", os.DevNull}
	case "claude-code-acp", "claude-agent-acp", "codex-acp":
		return nil
	case "gemini":
		return []string{"--acp"}
	default:
		return []string{"acp"}
	}
}

func acpFailure(err error, fallback string) string {
	switch {
	case errors.Is(err, errAcpPermission):
		return "The ACP CLI requested permission. Dex denied it because this session cannot ask the owner for approval."
	case errors.Is(err, errAcpVersion):
		return acpUpgrade
	default:
		return fallback
	}
}

type acpRPC struct {
	in     *bufio.Reader
	out    io.Writer
	cancel context.CancelFunc
}

func (p acpRPC) initialize() error {
	var hello struct {
		Version int `json:"protocolVersion"`
		Caps    struct {
			Session jsontext.Value `json:"session"`
		} `json:"capabilities"`
	}
	version := "(devel)"
	if info, ok := debug.ReadBuildInfo(); ok {
		version = cmp.Or(info.Main.Version, version)
	}
	params := map[string]any{
		"protocolVersion": 2, "capabilities": map[string]any{},
		"info": map[string]string{"name": "dex", "version": version},
	}
	if err := p.call(1, "initialize", params, &hello, nil); err != nil {
		if acpErrorCode(err) == -32022 {
			return errors.Join(errAcpVersion, err)
		}
		return err
	}
	if hello.Version != 2 || hello.Caps.Session.Kind() != '{' {
		return errAcpVersion
	}
	return nil
}

const acpTextLimit = 256 << 10
const acpToolFieldLimit = 32 << 10

func (p acpRPC) prompt(requestID int, id, text string, stream AcpStream) (answer, failure string, ended bool) {
	var accepted, active, revised bool
	var reason string
	var visible strings.Builder
	messages := acpMessages{left: acpTextLimit, shown: map[string]*strings.Builder{}}
	thoughts := acpMessages{left: acpTextLimit, shown: map[string]*strings.Builder{}}
	tools := map[string]*acpToolOutput{}
	prompt := map[string]any{"sessionId": id, "prompt": []map[string]string{{"type": "text", "text": text}}}
	err := p.exchange(requestID, "session/prompt", prompt, &ended, func(raw jsontext.Value) (bool, error) {
		var response struct {
			MessageID string `json:"messageId"`
		}
		if raw.Kind() == '{' && json.Unmarshal(raw, &response) == nil && response.MessageID != "" {
			accepted = true
		}
		return accepted && ended, nil
	}, func(raw jsontext.Value, denied bool) bool {
		if ended {
			return false // Later updates may be background work.
		}
		u := acpSessionUpdate(raw, id)
		if u.Type == "state_update" {
			switch u.State {
			case "running", "requires_action":
				active = true
			case "idle":
				if active {
					ended, reason = true, u.StopReason
				}
			}
			return accepted && ended
		}
		if revised || denied {
			return false // Keep waiting for the end without showing more output.
		}
		var delta string
		switch u.Type {
		case "agent_message", "agent_message_chunk":
			// Dex only appends answer text. An update to an earlier message ID appears after later messages.
			// Use one block per message if a CLI sends interleaved updates.
			delta, revised = messages.update(u, "\n[ACP answer cut at 256 KiB.]")
			if delta != "" {
				visible.WriteString(delta)
				if stream.OnText != nil {
					stream.OnText(delta)
				}
			}
		case "agent_thought", "agent_thought_chunk":
			if stream.OnThinking != nil {
				delta, revised = thoughts.update(u, "\n[ACP thinking cut at 256 KiB.]")
				if delta != "" {
					stream.OnThinking(delta)
				}
			}
		case "tool_call_update", "tool_call_content_chunk":
			if stream.OnTool != nil && u.ID != "" && len(u.ID) <= 4096 {
				out := tools[u.ID]
				if out == nil {
					out = new(acpToolOutput)
					tools[u.ID] = out
				}
				stream.OnTool(u.toolUpdate(out))
			}
		}
		if revised && stream.OnRevision != nil {
			stream.OnRevision()
		}
		return false
	})
	if _, ok := errors.AsType[acpRPCError](err); ok {
		return "", "The CLI rejected the ACP prompt. The prompt was not inserted.", ended
	}
	if err != nil {
		return "", acpFailure(err, AcpUnknownOutcome), ended
	}
	if revised {
		return "", acpRevisedMessage, ended
	}
	if reason == "" {
		return "", "The ACP turn ended with no stop reason.", ended
	}
	if reason != "end_turn" {
		return "", fmt.Sprintf("The ACP turn ended with stop reason %q.", acpPrefix(reason, 64)), ended
	}
	return visible.String(), "", ended
}

// Keep only the text Dex showed. A whole update cannot change that prefix.
type acpMessages struct {
	shown map[string]*strings.Builder
	left  int
}

func (m *acpMessages) update(u acpNotification, notice string) (delta string, revised bool) {
	if u.MessageID == "" || len(u.MessageID) > 4096 || len(u.Content) == 0 {
		return "", false
	}
	shown := m.shown[u.MessageID]
	if strings.HasSuffix(u.Type, "_chunk") {
		var block acpTextContent
		if json.Unmarshal(u.Content, &block) != nil || block.Type != "text" {
			return "", false
		}
		delta = block.Text
	} else {
		var blocks []acpTextContent
		if json.Unmarshal(u.Content, &blocks) != nil {
			return "", false
		}
		var whole strings.Builder
		for _, block := range blocks {
			if block.Type == "text" {
				whole.WriteString(block.Text)
			}
		}
		delta = whole.String()
		if shown != nil {
			var ok bool
			if delta, ok = strings.CutPrefix(delta, shown.String()); !ok {
				return "", true
			}
		}
	}
	if delta == "" || m.left < 0 {
		return "", false
	}
	text := acpPrefix(delta, m.left)
	if text != "" {
		if shown == nil {
			shown = new(strings.Builder)
			m.shown[u.MessageID] = shown
		}
		shown.WriteString(text)
	}
	if len(text) < len(delta) {
		m.left = -1
		return text + notice, false
	}
	m.left -= len(text)
	return text, false
}

func acpPrefix(text string, n int) string {
	if len(text) <= n {
		return text
	}
	for !utf8.RuneStart(text[n]) {
		n--
	}
	return strings.Clone(text[:n])
}

type acpTextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type acpNotification struct {
	Type       string         `json:"sessionUpdate"`
	MessageID  string         `json:"messageId"`
	State      string         `json:"state"`
	StopReason string         `json:"stopReason"`
	ID         string         `json:"toolCallId"`
	Title      string         `json:"title"`
	Name       string         `json:"name"`
	Kind       string         `json:"kind"`
	Status     string         `json:"status"`
	Content    jsontext.Value `json:"content"`
	RawInput   jsontext.Value `json:"rawInput"`
	RawOutput  jsontext.Value `json:"rawOutput"`
}

func acpSessionUpdate(raw jsontext.Value, id string) acpNotification {
	var notice struct {
		ID     string          `json:"sessionId"`
		Update acpNotification `json:"update"`
	}
	if json.Unmarshal(raw, &notice) != nil || notice.ID != id {
		return acpNotification{}
	}
	return notice.Update
}

func (u acpNotification) toolUpdate(out *acpToolOutput) AcpToolUpdate {
	update := AcpToolUpdate{
		ID: u.ID, Title: acpPrefix(u.Title, 1024), Name: acpPrefix(u.Name, 1024),
		Kind: acpPrefix(u.Kind, 64), Status: acpPrefix(u.Status, 64),
	}
	if len(u.RawInput) > acpToolFieldLimit {
		update.Input = "[ACP tool input cut at 32 KiB.]"
	} else if len(u.RawInput) > 0 {
		_ = json.Unmarshal(u.RawInput, &update.Input)
	}
	if u.Type == "tool_call_content_chunk" {
		if out.content.Len() == acpToolFieldLimit {
			return update
		}
		var block acpToolContent
		if json.Unmarshal(u.Content, &block) == nil {
			previousLen := out.content.Len()
			block.appendTo(out)
			if out.content.Len() != previousLen {
				update.Output = new(out.display())
			}
		}
		return update
	}
	patched := false
	if u.Content.Kind() == '[' || u.Content.Kind() == 'n' {
		var blocks []acpToolContent
		if json.Unmarshal(u.Content, &blocks) == nil {
			out.content.Reset()
			for _, block := range blocks {
				if !block.appendTo(out) {
					break
				}
			}
			patched = true
		}
	}
	if len(u.RawOutput) != 0 {
		var text string
		if u.RawOutput.Kind() == '"' {
			_ = json.Unmarshal(u.RawOutput, &text)
		} else if u.RawOutput.Kind() != 'n' {
			text = string(u.RawOutput)
		}
		out.raw = acpPrefix(text, acpToolFieldLimit)
		patched = true
	}
	if patched {
		update.Output = new(out.display())
	}
	return update
}

type acpToolContent struct {
	Type    string         `json:"type"`
	Content acpTextContent `json:"content"`
	Changes []struct {
		Path string `json:"path"`
	} `json:"changes"`
	TerminalID string `json:"terminalId"`
}

func (block acpToolContent) appendTo(out *acpToolOutput) bool {
	switch block.Type {
	case "content":
		if block.Content.Type == "text" {
			return out.append(block.Content.Text, true)
		}
	case "diff":
		for _, change := range block.Changes {
			if change.Path != "" && !out.append("Diff: "+acpPrefix(change.Path, acpToolFieldLimit), false) {
				return false
			}
		}
	case "terminal":
		if block.TerminalID != "" {
			return out.append("Terminal: "+acpPrefix(block.TerminalID, acpToolFieldLimit), false)
		}
	}
	return true
}

type acpToolOutput struct {
	content  strings.Builder
	raw      string
	lastText bool
}

func (out *acpToolOutput) display() string {
	return cmp.Or(out.content.String(), out.raw)
}

func (out *acpToolOutput) append(text string, isText bool) bool {
	if text == "" {
		return true
	}
	left := acpToolFieldLimit - out.content.Len()
	newline := out.content.Len() > 0 && (!out.lastText || !isText)
	if newline {
		left--
	}
	prefix := acpPrefix(text, max(0, left))
	if prefix != "" {
		if newline {
			out.content.WriteByte('\n')
		}
		out.content.WriteString(prefix)
		out.lastText = isText
	}
	return len(prefix) == len(text)
}

func (p acpRPC) write(packet map[string]any) error {
	packet["jsonrpc"] = "2.0"
	data, err := json.Marshal(packet, json.Deterministic(true))
	if err != nil {
		return err
	}
	_, err = p.out.Write(append(data, '\n'))
	return err
}

type acpRPCError struct{ code int }

func (e acpRPCError) Error() string { return fmt.Sprintf("ACP RPC error %d", e.code) }

func acpErrorCode(err error) int {
	rpc, _ := errors.AsType[acpRPCError](err)
	return rpc.code
}

func (p acpRPC) call(id int, method string, params map[string]any, result any, update func(jsontext.Value)) error {
	return p.exchange(id, method, params, nil, func(raw jsontext.Value) (bool, error) {
		if raw.Kind() != '{' {
			return false, errAcpTransport
		}
		if err := json.Unmarshal(raw, result); err != nil {
			return false, errors.Join(errAcpTransport, err)
		}
		return true, nil
	}, func(raw jsontext.Value, denied bool) bool {
		if !denied && update != nil {
			update(raw)
		}
		return false
	})
}

// A prompt can finish on a response or on a notification. Other calls finish
// on their response. Both paths handle agent requests while waiting.
func (p acpRPC) exchange(id int, method string, params map[string]any, turnEnded *bool, result func(jsontext.Value) (bool, error), update func(jsontext.Value, bool) bool) error {
	if err := p.write(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return errors.Join(errAcpTransport, err)
	}
	var responded bool
	var denied *time.Timer
	defer func() {
		if denied != nil {
			denied.Stop()
		}
	}()
	for {
		line, err := readACPLine(p.in)
		if err != nil {
			if denied != nil {
				return errAcpPermission
			}
			return errors.Join(errAcpTransport, err)
		}
		var packet struct {
			Version string         `json:"jsonrpc"`
			ID      jsontext.Value `json:"id"`
			Method  string         `json:"method"`
			Params  jsontext.Value `json:"params"`
			Result  jsontext.Value `json:"result"`
			Error   jsontext.Value `json:"error"`
		}
		if len(line) == 0 || json.Unmarshal(line, &packet) != nil || packet.Version != "2.0" {
			continue
		}
		if packet.Method == "" {
			if responded || string(packet.ID) != strconv.Itoa(id) {
				continue // Only the first response to this call can end it.
			}
			responded = len(packet.Result) != 0 || len(packet.Error) != 0
			if len(packet.Error) != 0 {
				var rpc struct {
					Code    *int    `json:"code"`
					Message *string `json:"message"`
				}
				if len(packet.Result) != 0 || packet.Error.Kind() != '{' || json.Unmarshal(packet.Error, &rpc) != nil || rpc.Code == nil || rpc.Message == nil {
					return errAcpTransport
				}
				if denied != nil {
					return errAcpPermission
				}
				return acpRPCError{code: *rpc.Code}
			}
			if done, err := result(packet.Result); done || err != nil {
				if denied != nil {
					return errAcpPermission
				}
				return err
			}
			continue
		}
		if len(packet.ID) == 0 {
			if packet.Method == "session/update" && update(packet.Params, denied != nil) {
				if denied != nil {
					return errAcpPermission
				}
				return nil
			}
			continue
		}
		if packet.ID.Kind() != '"' && packet.ID.Kind() != '0' {
			continue
		}
		if packet.Method == "session/request_permission" {
			if denied == nil && (turnEnded == nil || !*turnEnded) {
				denied = time.AfterFunc(3*time.Second, p.cancel)
			}
			if err := p.write(map[string]any{"id": packet.ID, "result": map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}}); err != nil {
				if denied != nil {
					return errAcpPermission
				}
				return errors.Join(errAcpTransport, err)
			}
			continue
		}
		if err := p.write(map[string]any{"id": packet.ID, "error": map[string]any{"code": -32601, "message": "Method not supported"}}); err != nil {
			if denied != nil {
				return errAcpPermission
			}
			return errors.Join(errAcpTransport, err)
		}
	}
}

// Bound memory per line, not per turn. Drop an oversized line and resume at
// the next newline; large diff updates must not break the protocol stream.
func readACPLine(in *bufio.Reader) ([]byte, error) {
	const maxLine = 16 << 20
	var line []byte
	oversized := false
	for {
		part, err := in.ReadSlice('\n')
		if !oversized {
			switch {
			case len(line)+len(part) > maxLine:
				line, oversized = nil, true
			case line == nil && err == nil:
				return part, nil
			default:
				line = append(line, part...)
			}
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, err
		}
	}
}

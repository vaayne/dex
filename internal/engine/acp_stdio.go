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
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

// AcpUnknownOutcome warns that a sent prompt may have changed the project.
const AcpUnknownOutcome = "ACP prompt outcome is unknown. Check the project before sending a new message."

var (
	errAcpTransport  = errors.New("ACP connection ended")
	errAcpPermission = errors.New("ACP permission denied")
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
	ID, Title, Kind, Status string
	Input                   any
	Output                  string
}

// AcpStream receives updates in wire order on the prompt goroutine. Each callback is optional.
type AcpStream struct {
	OnText     func(delta string)
	OnThinking func(delta string)
	OnTool     func(update AcpToolUpdate)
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
	confirmed := false
	defer func() {
		var drained chan struct{}
		if confirmed && ctx.Err() == nil {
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
		if !acpGroupExists(group) {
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
		return "", acpFailure(err, "The CLI did not initialize with ACP v1 and session loading. Check the CLI and its login.")
	}
	params := map[string]any{"cwd": binding.Cwd, "mcpServers": []any{}}
	id := binding.ExternalID
	var session acpSessionResult
	if id == "" {
		if err := claimCreation(ctx); err != nil {
			return "", "Could not reserve the ACP session."
		}
		if err := p.call(2, "session/new", params, &session, nil); err != nil || session.ID == "" || len(session.ID) > 4096 {
			return "", acpFailure(err, "ACP session creation was not confirmed. Start a new session.")
		}
		if err := confirmCreation(ctx, session.ID); err != nil {
			return "", "Could not save the ACP session. No prompt was sent."
		}
		id = session.ID
	} else {
		params["sessionId"] = id
		if err := p.call(2, "session/load", params, &session, nil); err != nil {
			return "", acpFailure(err, "The CLI could not load the original ACP session. No replacement was created.")
		}
	}
	nextID := 3
	if err := applyAcpConfigOptions(p, &nextID, id, session.ConfigOptions, binding); err != nil {
		confirmed = true // Let the CLI save the session even though no prompt ran.
		return "", "ACP could not apply the selected model or mode."
	}
	if ctx.Err() != nil {
		return "", "The ACP request ended before Dex sent a prompt."
	}
	answer, failure = p.prompt(nextID, id, text, stream)
	confirmed = failure == ""
	return answer, failure
}

type acpSessionResult struct {
	ID            string            `json:"sessionId"`
	ConfigOptions []acpConfigOption `json:"configOptions"`
	Models        struct {
		Available []struct {
			ID   string `json:"modelId"`
			Name string `json:"name"`
		} `json:"availableModels"`
	} `json:"models"`
	Modes struct {
		Available []ACPMode `json:"availableModes"`
	} `json:"modes"`
}

type acpConfigOption struct {
	ID           string      `json:"id"`
	Category     string      `json:"category"`
	CurrentValue string      `json:"currentValue"`
	Options      []acpChoice `json:"options"`
}

type acpChoice struct {
	Value       string      `json:"value"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Options     []acpChoice `json:"options"`
}

func acpOption(options []acpConfigOption, category string) acpConfigOption {
	for _, opt := range options {
		if opt.ID != "" && (opt.Category == category || opt.ID == category) {
			return opt
		}
	}
	return acpConfigOption{}
}

func (opt acpConfigOption) choices(yield func(acpChoice) bool) {
	for _, choice := range opt.Options {
		if choice.Value != "" && !yield(choice) {
			return
		}
		for _, grouped := range choice.Options {
			if grouped.Value != "" && !yield(grouped) {
				return
			}
		}
	}
}

func applyAcpConfigOptions(p acpRPC, nextID *int, sessionID string, configOptions []acpConfigOption, binding AcpBinding) error {
	for _, selection := range []struct{ category, value string }{
		{"model", binding.ModelID}, {"thought_level", binding.ThinkingLevel}, {"mode", binding.Mode},
	} {
		if selection.value == "" || selection.category == "model" && selection.value == "default" {
			continue
		}
		opt := acpOption(configOptions, selection.category)
		if opt.CurrentValue == selection.value {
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
				"sessionId": sessionID, "configId": opt.ID, "value": selection.value,
			}, &result, nil)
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
	if errors.Is(err, errAcpPermission) {
		return "The ACP CLI requested permission. Dex denied it because this session cannot ask the owner for approval."
	}
	return fallback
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
			Load bool `json:"loadSession"`
		} `json:"agentCapabilities"`
	}
	if err := p.call(1, "initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}}, &hello, nil); err != nil {
		return err
	}
	if hello.Version != 1 || !hello.Caps.Load {
		return errors.New("the CLI must support ACP v1 with session loading; update or select another CLI")
	}
	return nil
}

const acpTextLimit = 256 << 10
const acpToolFieldLimit = 32 << 10

func (p acpRPC) prompt(requestID int, id, text string, stream AcpStream) (string, string) {
	var visible strings.Builder
	textLeft, thinkingLeft := acpTextLimit, acpTextLimit
	var stop struct {
		Reason string `json:"stopReason"`
	}
	prompt := map[string]any{"sessionId": id, "prompt": []map[string]string{{"type": "text", "text": text}}}
	err := p.call(requestID, "session/prompt", prompt, &stop, func(update jsontext.Value) {
		var notice struct {
			ID     string          `json:"sessionId"`
			Update acpNotification `json:"update"`
		}
		if json.Unmarshal(update, &notice) != nil || notice.ID != id {
			return
		}
		u := notice.Update
		switch u.Type {
		case "agent_message_chunk", "agent_thought_chunk":
			var content acpTextContent
			if json.Unmarshal(u.Content, &content) != nil || content.Type != "text" || content.Text == "" {
				return
			}
			if u.Type == "agent_thought_chunk" {
				if stream.OnThinking != nil {
					if delta := acpChunk(content.Text, &thinkingLeft, "\n[ACP thinking cut at 256 KiB.]"); delta != "" {
						stream.OnThinking(delta)
					}
				}
				return
			}
			if delta := acpChunk(content.Text, &textLeft, "\n[ACP answer cut at 256 KiB.]"); delta != "" {
				visible.WriteString(delta)
				if stream.OnText != nil {
					stream.OnText(delta)
				}
			}
		case "tool_call", "tool_call_update":
			if stream.OnTool != nil && u.ID != "" && len(u.ID) <= 4096 {
				stream.OnTool(u.toolUpdate())
			}
		}
	})
	if err != nil || stop.Reason != "end_turn" {
		return "", acpFailure(err, AcpUnknownOutcome)
	}
	return visible.String(), ""
}

// Use the same boundary and truncation notice for live text and the receipt.
func acpChunk(text string, left *int, notice string) string {
	if *left < 0 {
		return ""
	}
	if len(text) > *left {
		text = acpPrefix(text, *left) + notice
		*left = -1
		return text
	}
	*left -= len(text)
	return text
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
	Type      string         `json:"sessionUpdate"`
	ID        string         `json:"toolCallId"`
	Title     string         `json:"title"`
	Kind      string         `json:"kind"`
	Status    string         `json:"status"`
	Content   jsontext.Value `json:"content"`
	RawInput  jsontext.Value `json:"rawInput"`
	RawOutput jsontext.Value `json:"rawOutput"`
}

func (u acpNotification) toolUpdate() AcpToolUpdate {
	update := AcpToolUpdate{ID: u.ID, Title: acpPrefix(u.Title, 1024), Kind: acpPrefix(u.Kind, 64), Status: acpPrefix(u.Status, 64)}
	if len(u.RawInput) > acpToolFieldLimit {
		update.Input = "[ACP tool input cut at 32 KiB.]"
	} else if len(u.RawInput) > 0 {
		_ = json.Unmarshal(u.RawInput, &update.Input)
	}
	if raw := u.RawOutput; len(raw) > 0 && raw.Kind() != 'n' {
		if raw.Kind() == '"' {
			_ = json.Unmarshal(raw, &update.Output)
		} else {
			update.Output = acpPrefix(string(raw), acpToolFieldLimit)
		}
	}
	if update.Output != "" {
		update.Output = acpPrefix(update.Output, acpToolFieldLimit)
		return update
	}
	var blocks []struct {
		Type       string         `json:"type"`
		Content    acpTextContent `json:"content"`
		Text       string         `json:"text"`
		Path       string         `json:"path"`
		TerminalID string         `json:"terminalId"`
		Output     string         `json:"output"`
	}
	if json.Unmarshal(u.Content, &blocks) != nil {
		return update
	}
	var out strings.Builder
	for _, block := range blocks {
		var text string
		switch block.Type {
		case "content":
			if block.Content.Type == "text" {
				text = block.Content.Text
			}
		case "text":
			text = block.Text
		case "diff":
			if block.Path != "" {
				text = "Diff: " + acpPrefix(block.Path, acpToolFieldLimit)
			}
		case "terminal":
			text = block.Output
			if text == "" && block.TerminalID != "" {
				text = "Terminal: " + acpPrefix(block.TerminalID, acpToolFieldLimit)
			}
		}
		if text == "" {
			continue
		}
		if out.Len() != 0 {
			out.WriteByte('\n')
		}
		left := acpToolFieldLimit - out.Len()
		out.WriteString(acpPrefix(text, left))
		if len(text) >= left {
			break
		}
	}
	update.Output = out.String()
	return update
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

func (p acpRPC) call(id int, method string, params map[string]any, result any, update func(jsontext.Value)) error {
	if err := p.write(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return errors.Join(errAcpTransport, err)
	}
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
			if string(packet.ID) != strconv.Itoa(id) {
				continue // Only the response to this call can end it.
			}
			if denied != nil {
				return errAcpPermission
			}
			if len(packet.Error) != 0 || packet.Result.Kind() != '{' || json.Unmarshal(packet.Result, result) != nil {
				return errAcpTransport
			}
			return nil
		}
		if len(packet.ID) == 0 {
			if denied == nil && update != nil && packet.Method == "session/update" {
				update(packet.Params)
			}
			continue
		}
		if packet.ID.Kind() != '"' && packet.ID.Kind() != '0' {
			continue
		}
		if packet.Method == "session/request_permission" {
			if denied == nil {
				denied = time.AfterFunc(3*time.Second, p.cancel)
			}
			if err := p.write(map[string]any{"id": packet.ID, "result": map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}}); err != nil {
				return errAcpPermission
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

package engine

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/recally-io/dex/internal/acpproc"
	"github.com/recally-io/dex/internal/runner"
)

// AcpUnknownOutcome warns that a sent prompt may have changed the project.
const AcpUnknownOutcome = "ACP prompt outcome is unknown. Check the project before sending a new message."

const (
	acpLoginRequired = "Log in to the CLI on the Dex host."
	acpUpgrade       = "The CLI must support ACP v2 with sessions or ACP v1 with session resume or load. Update the CLI or its ACP adapter."
)

const acpClaudeSchedules = "ScheduleWakeup CronCreate CronDelete CronList RemoteTrigger Monitor"
const acpClaudeHostTools = "EnterWorktree ExitWorktree SendToProject SendToProjectContext PushNotification " +
	"Skill McpTaskCheck ReportFindings DesignSync EnterPlanMode ExitPlanMode"

const acpClaudeToolNote = "Dex tools are named mcp__dex__<tool>. Use mcp__dex__session_new, mcp__dex__session_send, and mcp__dex__session_fork for delegation. " +
	"Use mcp__dex__process_start for background commands and Dex automation tools for schedules. " +
	"Do not use Bash run_in_background. The CLI process ends with the turn."

const acpClaudeNoDexToolNote = "Do not start background work. Do not use Bash run_in_background. The CLI process ends with the turn."

var (
	errAcpTransport  = errors.New("ACP connection ended")
	errAcpPermission = errors.New("ACP permission denied")
	errAcpVersion    = errors.New("unsupported ACP protocol or capabilities")
	errAcpChoice     = errors.New("ACP option is not available")
	errAcpCreation   = "ACP session creation was not confirmed. Send a new message to try again."
)

// AcpBinding records a CLI session on one host, OS account, and project path.
type AcpBinding struct {
	Command, Args, HostKey, Cwd, ExternalID string
	AutoApprove                             bool
	ModelID, ThinkingLevel, Mode, RunnerID  string
	remote                                  *remoteAcpLauncher
	CreationStarted                         bool
	ProcessGroup                            int
	MCPServers                              []AcpMCPServer
	Instructions                            string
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
	key, err := acpproc.HostKey(a.config.Home)
	if err := ctx.Err(); err != nil {
		return AcpBinding{}, err
	}
	if err != nil {
		return AcpBinding{}, errors.Join(ErrInvalidInput, err)
	}
	return AcpBinding{HostKey: key, Cwd: cwd}, nil
}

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
}

// PromptAcp runs one prompt in a new process. The caller claims the turn before
// calling PromptAcp. Creation and process records must be durable before use.
func (a *Bots) PromptAcp(ctx context.Context, binding AcpBinding, text string, stream AcpStream, setGroup func(context.Context, int, int) error, claimCreation func(context.Context) error, confirmCreation func(context.Context, string) error) (answer, failure string) {
	if binding.ExternalID == "" && binding.CreationStarted {
		return "", errAcpCreation
	}
	remote := binding.RunnerID != "" && binding.RunnerID != runner.LocalID
	var launcher acpLauncher
	if remote {
		verified, err := a.verifyRemoteAcpTurn(ctx, binding)
		if err != nil {
			return "", err.Error()
		}
		launcher = verified
	} else {
		pin, err := a.PinAcp(ctx, binding.Cwd)
		if err != nil || pin.Cwd != binding.Cwd || pin.HostKey != binding.HostKey {
			return "", "The original local ACP host, home, or project directory is unavailable."
		}
		if old := binding.ProcessGroup; old != 0 {
			if acpproc.GroupExists(old) {
				return "", AcpPreviousProcess
			}
			if err := setGroup(ctx, old, 0); err != nil {
				return "", "Could not clear the previous ACP process record."
			}
			binding.ProcessGroup = 0
		}
		local, err := a.localAcpLauncher(binding)
		if err != nil {
			return "", "ACP executable not found. Check the CLI path on the Dex host."
		}
		launcher = local
	}
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(a.config.AcpTimeout, acpDefaultTimeout))
	defer cancel()
	proc, err := launcher.start(ctx, binding)
	if err != nil {
		if remote {
			return "", remoteAcpStartFailure(err)
		}
		return "", "Could not start the local ACP CLI."
	}
	group := proc.pgid
	// A crash before this write leaves no process that saw an ACP request.
	if err := setGroup(ctx, binding.ProcessGroup, group); err != nil {
		proc.stop(false)
		if remote {
			return "", "Could not save the ACP process record. No prompt was sent."
		}
		return "", "Could not save the local ACP process record. No prompt was sent."
	}
	p := acpRPC{out: proc.stdin, in: bufio.NewReader(proc.stdout), cancel: cancel, autoApprove: binding.AutoApprove}
	defer func() {
		var drained chan struct{}
		if ctx.Err() == nil {
			drained = make(chan struct{})
			go func() {
				defer close(drained)
				_, _ = io.Copy(io.Discard, p.in)
			}()
		}
		groupGone := proc.stop(true)
		if drained != nil {
			<-drained
		}
		if groupGone {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_ = setGroup(cleanup, group, 0)
		}
	}()
	if err := p.initialize(); err != nil {
		return "", acpFailure(err, "The CLI did not initialize with ACP. Check the CLI and its login.")
	}
	servers := binding.MCPServers
	if remote || servers == nil {
		servers = []AcpMCPServer{}
	}
	params := map[string]any{"cwd": binding.Cwd, "mcpServers": servers}
	switch filepath.Base(binding.Command) {
	case "claude-agent-acp", "claude-code-acp":
		disallowed, note := acpClaudeSchedules+" "+acpClaudeHostTools, acpClaudeNoDexToolNote
		if len(servers) != 0 {
			disallowed = "Agent ListAgents SendMessage " + acpClaudeSchedules + " TaskStop " + acpClaudeHostTools
			note = acpClaudeToolNote
		}
		params["_meta"] = map[string]any{"claudeCode": map[string]any{
			"options": map[string]any{"disallowedTools": strings.Fields(disallowed)},
		}}
		if binding.Instructions != "" {
			note = binding.Instructions + "\n\n" + note
		}
		params["systemPrompt"] = map[string]any{
			"mode": "append", "content": []map[string]string{{"type": "text", "text": note}},
		}
	}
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
				return "", acpLoginMessage(remote) + " Then send a new message."
			}
			return "", acpFailure(err, errAcpCreation)
		}
		if err := confirmCreation(ctx, session.ID); err != nil {
			return "", "Could not save the ACP session. No prompt was sent."
		}
		id = session.ID
		nextID++
	}
	// ACP v2 resumes even a new session to get its state snapshot without replay.
	// ACP v1 does not report session state.
	if !p.v1 || !creating {
		params["sessionId"] = id
		var state string
		var loadOptions []acpConfigOption
		var onUpdate func(jsontext.Value)
		method := "session/resume"
		if p.loadSession {
			method = "session/load"
			// Keep configuration updates and ignore replayed history.
			onUpdate = func(raw jsontext.Value) {
				if u := acpSessionUpdate(raw, id); u.Type == "config_option_update" {
					loadOptions = u.ConfigOptions
				}
			}
		} else if !p.v1 {
			onUpdate = func(raw jsontext.Value) {
				if u := acpSessionUpdate(raw, id); u.Type == "state_update" {
					state = u.State
				}
			}
		}
		var resumed acpSessionResult
		if err := p.call(nextID, method, params, &resumed, onUpdate); err != nil {
			if creating {
				return "", acpFailure(err, "The CLI could not resume the new ACP session.") + " No prompt was sent."
			}
			if acpErrorCode(err) == -32002 {
				return "", "The CLI could not find the original ACP session. Send a new message to try again."
			}
			return "", acpFailure(err, "The CLI could not resume the original ACP session. No replacement was created.")
		}
		if !p.v1 && state != "idle" {
			return "", "The CLI session is not idle yet."
		}
		if resumed.ConfigOptions != nil {
			session.ConfigOptions = resumed.ConfigOptions
		} else if loadOptions != nil {
			session.ConfigOptions = loadOptions
		}
		nextID++
	}
	if err := applyAcpConfigOptions(p, &nextID, id, session.ConfigOptions, binding); err != nil {
		return "", acpFailure(err, "ACP could not apply the selected model or mode.")
	}
	if ctx.Err() != nil {
		return "", "The ACP request ended before Dex sent a prompt."
	}
	return p.prompt(nextID, id, text, stream)
}

type acpSessionResult struct {
	ID            string            `json:"sessionId"`
	ConfigOptions []acpConfigOption `json:"configOptions"`
	v1            bool
}

func (s acpSessionResult) validID() bool { return s.ID != "" && len(s.ID) <= 4096 }

type acpConfigOption struct {
	ID           string         `json:"configId"`
	V1ID         jsontext.Value `json:"id"`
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

func acpOption(options []acpConfigOption, category string, v1 bool) acpConfigOption {
	var fallback acpConfigOption
	for _, opt := range options {
		if opt.Type != "select" {
			continue
		}
		if v1 && opt.ID == "" && opt.V1ID.Kind() == '"' {
			_ = json.Unmarshal(opt.V1ID, &opt.ID)
		}
		if opt.ID == "" {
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

func applyAcpConfigOptions(p acpRPC, nextID *int, sessionID string, configOptions []acpConfigOption, binding AcpBinding) error {
	for _, selection := range []struct{ category, value string }{
		{"model", binding.ModelID}, {"thought_level", binding.ThinkingLevel}, {"mode", binding.Mode},
	} {
		if selection.value == "" {
			continue
		}
		opt := acpOption(configOptions, selection.category, p.v1)
		if opt.ID == "" && selection.category == "model" && selection.value == "default" {
			continue
		}
		available := false
		for choice := range opt.choices {
			if choice.Value == selection.value {
				available = true
				break
			}
		}
		if !available {
			if selection.category == "thought_level" {
				continue
			}
			return fmt.Errorf("%w: %s %q", errAcpChoice, selection.category, selection.value)
		}
		var current string
		if len(opt.CurrentValue) != 0 {
			if err := json.Unmarshal(opt.CurrentValue, &current); err != nil {
				return err
			}
		}
		if current == selection.value {
			continue
		}
		var result struct {
			ConfigOptions []acpConfigOption `json:"configOptions"`
		}
		err := p.call(*nextID, "session/set_config_option", map[string]any{
			"sessionId": sessionID, "configId": opt.ID, "type": "id", "value": selection.value,
		}, &result, nil)
		if err != nil {
			return err
		}
		*nextID++
		// A model change can change the available values for other options.
		if result.ConfigOptions != nil {
			configOptions = result.ConfigOptions
		}
	}
	return nil
}

func acpFailure(err error, fallback string) string {
	switch {
	case errors.Is(err, errAcpPermission):
		return "The ACP CLI requested permission. Dex denied it because this session cannot ask the owner for approval."
	case errors.Is(err, errAcpVersion):
		return acpUpgrade
	case errors.Is(err, errAcpChoice):
		return err.Error()
	default:
		return fallback
	}
}

type acpRPC struct {
	in          *bufio.Reader
	out         io.Writer
	cancel      context.CancelFunc
	v1          bool
	loadSession bool
	autoApprove bool
}

func (p *acpRPC) initialize() error {
	var hello struct {
		Version int `json:"protocolVersion"`
		Caps    struct {
			Session jsontext.Value `json:"session"`
		} `json:"capabilities"`
		AgentCaps jsontext.Value `json:"agentCapabilities"`
	}
	version := "(devel)"
	if info, ok := debug.ReadBuildInfo(); ok {
		version = cmp.Or(info.Main.Version, version)
	}
	info := map[string]string{"name": "dex", "version": version}
	params := map[string]any{
		"protocolVersion": 2, "capabilities": map[string]any{}, "info": info,
		"clientCapabilities": map[string]any{}, "clientInfo": info,
	}
	if err := p.call(1, "initialize", params, &hello, nil); err != nil {
		if acpErrorCode(err) == -32022 {
			return errors.Join(errAcpVersion, err)
		}
		return err
	}
	switch hello.Version {
	case 1:
		var caps struct {
			Session struct {
				Resume jsontext.Value `json:"resume"`
			} `json:"sessionCapabilities"`
			LoadSession bool `json:"loadSession"`
		}
		if json.Unmarshal(hello.AgentCaps, &caps) == nil {
			resume := caps.Session.Resume.Kind() == '{'
			if resume || caps.LoadSession {
				p.v1, p.loadSession = true, !resume
				return nil
			}
		}
	case 2:
		if hello.Caps.Session.Kind() == '{' {
			return nil
		}
	}
	return errAcpVersion
}

const acpTextLimit = 256 << 10
const acpToolFieldLimit = 32 << 10

func (p acpRPC) prompt(requestID int, id, text string, stream AcpStream) (answer, failure string) {
	var accepted, active, ended bool
	var reason string
	var visible strings.Builder
	messages := acpMessages{left: acpTextLimit, shown: map[string]*strings.Builder{}}
	thoughts := acpMessages{left: acpTextLimit, shown: map[string]*strings.Builder{}}
	tools := map[string]*acpToolOutput{}
	prompt := map[string]any{"sessionId": id, "prompt": []map[string]string{{"type": "text", "text": text}}}
	err := p.exchange(requestID, "session/prompt", prompt, func(raw jsontext.Value) (bool, error) {
		if p.v1 {
			var response struct {
				StopReason string `json:"stopReason"`
			}
			if raw.Kind() != '{' || json.Unmarshal(raw, &response) != nil {
				return false, errAcpTransport
			}
			reason = response.StopReason
			return true, nil
		}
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
		if !p.v1 && u.Type == "state_update" {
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
		if denied {
			return false // Keep waiting for the end without showing more output.
		}
		if p.v1 && u.MessageID == "" && (u.Type == "agent_message_chunk" || u.Type == "agent_thought_chunk") {
			u.MessageID = "v1"
		}
		var delta string
		switch u.Type {
		case "agent_message", "agent_message_chunk":
			// Dex only appends answer text. An update to an earlier message ID appears after later messages.
			// Use one block per message if a CLI sends interleaved updates.
			delta = messages.update(u, "\n[ACP answer cut at 256 KiB.]")
			if delta != "" {
				visible.WriteString(delta)
				if stream.OnText != nil {
					stream.OnText(delta)
				}
			}
		case "agent_thought", "agent_thought_chunk":
			if stream.OnThinking != nil {
				delta = thoughts.update(u, "\n[ACP thinking cut at 256 KiB.]")
				if delta != "" {
					stream.OnThinking(delta)
				}
			}
		case "tool_call", "tool_call_update", "tool_call_content_chunk":
			if stream.OnTool != nil && u.ID != "" && len(u.ID) <= 4096 {
				out := tools[u.ID]
				if out == nil {
					out = new(acpToolOutput)
					tools[u.ID] = out
				}
				stream.OnTool(u.toolUpdate(out))
			}
		}
		return false
	})
	if _, ok := errors.AsType[acpRPCError](err); ok && !p.v1 {
		return "", "The CLI rejected the ACP prompt. The prompt was not inserted."
	}
	if err != nil {
		return "", acpFailure(err, AcpUnknownOutcome)
	}
	if reason == "" {
		return "", "The ACP turn ended with no stop reason."
	}
	if reason != "end_turn" {
		return "", fmt.Sprintf("The ACP turn ended with stop reason %q.", acpPrefix(reason, 64))
	}
	return visible.String(), ""
}

// Keep only the text Dex showed. A whole update cannot change that prefix.
type acpMessages struct {
	shown map[string]*strings.Builder
	left  int
}

func (m *acpMessages) update(u acpNotification, notice string) (delta string) {
	if u.MessageID == "" || len(u.MessageID) > 4096 || len(u.Content) == 0 {
		return ""
	}
	shown := m.shown[u.MessageID]
	if strings.HasSuffix(u.Type, "_chunk") {
		var block acpTextContent
		if json.Unmarshal(u.Content, &block) != nil || block.Type != "text" {
			return ""
		}
		delta = block.Text
	} else {
		var blocks []acpTextContent
		if json.Unmarshal(u.Content, &blocks) != nil {
			return ""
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
				return ""
			}
		}
	}
	if delta == "" || m.left < 0 {
		return ""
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
		return text + notice
	}
	m.left -= len(text)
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
	Type          string            `json:"sessionUpdate"`
	MessageID     string            `json:"messageId"`
	State         string            `json:"state"`
	StopReason    string            `json:"stopReason"`
	ID            string            `json:"toolCallId"`
	Title         string            `json:"title"`
	Name          string            `json:"name"`
	Kind          string            `json:"kind"`
	Status        string            `json:"status"`
	Content       jsontext.Value    `json:"content"`
	RawInput      jsontext.Value    `json:"rawInput"`
	RawOutput     jsontext.Value    `json:"rawOutput"`
	ConfigOptions []acpConfigOption `json:"configOptions"`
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
	return p.exchange(id, method, params, func(raw jsontext.Value) (bool, error) {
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
func (p acpRPC) exchange(id int, method string, params map[string]any, result func(jsontext.Value) (bool, error), update func(jsontext.Value, bool) bool) error {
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
				continue
			}
			if len(packet.Error) != 0 {
				var rpc struct {
					Code int `json:"code"`
				}
				if json.Unmarshal(packet.Error, &rpc) != nil {
					return errAcpTransport
				}
				if denied != nil {
					return errAcpPermission
				}
				return acpRPCError{code: rpc.Code}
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
			outcome := map[string]string{"outcome": "cancelled"}
			if p.autoApprove && denied == nil {
				if id := acpAllowOnce(packet.Params); id != "" {
					outcome = map[string]string{"outcome": "selected", "optionId": id}
				}
			}
			if outcome["outcome"] == "cancelled" && denied == nil {
				denied = time.AfterFunc(3*time.Second, p.cancel)
			}
			if err := p.write(map[string]any{"id": packet.ID, "result": map[string]any{"outcome": outcome}}); err != nil {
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

func acpAllowOnce(raw jsontext.Value) string {
	var params struct {
		Options []struct {
			Kind string `json:"kind"`
			ID   string `json:"optionId"`
		} `json:"options"`
	}
	if json.Unmarshal(raw, &params) == nil {
		for _, option := range params.Options {
			if option.Kind == "allow_once" {
				return option.ID
			}
		}
	}
	return ""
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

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
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/recally-io/dex/internal/acpproc"
	"github.com/recally-io/dex/internal/runner"
	"github.com/recally-io/dex/internal/runner/outbound"
)

// AcpUnknownOutcome warns that a sent prompt may have changed the project.
const AcpUnknownOutcome = "ACP prompt outcome is unknown. Check the project before sending a new message."

const (
	acpDefaultTimeout = 30 * time.Minute
	// PiG retries errors by their text. Keep words such as "timed out" out of these two messages.
	acpIdleLimitMessage = "The CLI sent no output for 30 minutes. Dex stopped it. Earlier work may have changed the project. Check the project before sending a new message."
	acpPromptError      = "The CLI returned an error for the prompt. Earlier work may have changed the project. Check the project before sending a new message."
	acpLoginRequired    = "Log in to the CLI on the Dex host."
	acpUpgrade          = "The CLI must support ACP v2 with sessions or ACP v1 with session resume or load. Update the CLI or its ACP adapter."
)

const acpClaudeSchedules = "ScheduleWakeup CronCreate CronDelete CronList RemoteTrigger Monitor"
const acpClaudeHostTools = "EnterWorktree ExitWorktree SendToProject SendToProjectContext PushNotification " +
	"Skill McpTaskCheck ReportFindings DesignSync EnterPlanMode ExitPlanMode"

const acpNoDexToolNote = "Do not start background work or schedules. Do not use Bash run_in_background. The CLI process ends with the turn."

var (
	errAcpTransport  = errors.New("ACP connection ended")
	errAcpPermission = errors.New("ACP permission denied")
	errAcpVersion    = errors.New("unsupported ACP protocol or capabilities")
	errAcpChoice     = errors.New("ACP option is not available")
	errAcpNotIdle    = errors.New("ACP session is not idle")
	errAcpIdleLimit  = errors.New("ACP idle limit reached")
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
	DexPrompt                               string
	DexTools                                []string
	Instructions, InstructionsHash          string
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
	Output                        *string          // nil leaves the output unchanged.
	location                      *acpToolLocation // nil leaves the location unchanged.
	plan                          bool
}

// AcpStream receives updates in wire order on the prompt goroutine. Each callback is optional.
type AcpStream struct {
	OnText        func(delta string)
	OnThinking    func(delta string)
	OnTool        func(update AcpToolUpdate)
	OnCompaction  func(AcpCompactionUpdate)
	OnSafeFailure func()
	// Next ends the current response. It returns the request whose response gets the later updates.
	Next func(requestID string) (AcpRequest, bool)
}

// AcpSteer sends a queued input to the active prompt. It does nothing if the prompt
// has ended or another input waits. Claim runs before the CLI can see the input.
type AcpSteer func(requestID, text string, claim func() error) error

// AcpPrompt carries the new input and the context to use with either CLI session.
// Handoff is only called when Dex creates a new CLI session.
type AcpPrompt struct {
	BotID              string
	Attachments        []Attachment
	InputID, SeenInput int64
	Text, InputText    string
	Handoff            func() string
	UserMessage        bool
}

// AcpTurnHooks update the claimed turn's binding and revoke its tool grant.
type AcpTurnHooks struct {
	SetGroup        func(context.Context, int, int) error
	ClaimCreation   func(context.Context) error
	ConfirmCreation func(context.Context, string) error
	SetInput        func(context.Context, int64) error
	ReplaceSession  func(context.Context, string) error
	Commands        func() []ACPCommand
	OnMetadata      func(AcpMetadata)
	OnInstructions  func(string)
	OnSafeFailure   func()
	OnInteraction   acpInteractionHook
	// The prompt goroutine calls these hooks. OnInserted gets the answer before the steered input.
	OnSteerable      func(AcpSteer)
	AllowSteerConfig func(AcpCurrentConfig) bool
	OnInserted       func(requestID, answer string)
	OnRejected       func(requestID string)
	Revoke           func()
	Log              *slog.Logger
}

// PromptAcp runs one prompt in a new process. The caller claims the turn before
// calling PromptAcp. Creation and process records must be durable before use.
func (a *Bots) PromptAcp(ctx context.Context, binding AcpBinding, prompt AcpPrompt, stream AcpStream, hooks AcpTurnHooks) (answer, failure string) {
	caller := ctx
	safeFailure, idleLimit := true, false
	defer func() {
		if failure != "" && safeFailure && !idleLimit && caller.Err() == nil && hooks.OnSafeFailure != nil {
			hooks.OnSafeFailure()
		}
	}()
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
			if err := hooks.SetGroup(ctx, old, 0); err != nil {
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
	ctx, stopTurn := context.WithCancelCause(ctx)
	defer stopTurn(nil)
	procCtx, kill := context.WithCancel(context.WithoutCancel(ctx))
	limit := cmp.Or(a.config.AcpTimeout, acpDefaultTimeout)
	idle := time.AfterFunc(limit, func() { stopTurn(errAcpIdleLimit) })
	p := acpRPC{ctx: ctx, cancel: kill, autoApprove: binding.AutoApprove, onLine: func() { idle.Reset(limit) }}
	p.interactions.onRequest, p.interactions.cli = hooks.OnInteraction, filepath.Base(binding.Command)
	defer p.interactions.work.Wait()
	defer func() {
		idle.Stop()
		if errors.Is(context.Cause(ctx), errAcpIdleLimit) {
			idleLimit = true
			answer, failure = "", acpIdleLimitMessage
		}
		hooks.Log.InfoContext(ctx, "ACP turn", "v1", p.v1, "outcome", acpOutcome(ctx, failure),
			"last_message", p.lastType, "last_message_at", p.lastAt, "protocol_version", p.protocolVersion)
	}()
	var prompted atomic.Pointer[string]
	stopDone := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(stopDone)
		id := prompted.Load()
		if id == nil {
			hooks.Revoke()
			kill()
			return
		}
		// The write can block. Start the deadline before touching the pipe.
		deadline := time.AfterFunc(3*time.Second, kill)
		defer deadline.Stop()
		hooks.Revoke()
		_ = p.write(map[string]any{"method": "session/cancel", "params": map[string]string{"sessionId": *id}})
		<-procCtx.Done()
	})
	defer func() {
		stopped := stop()
		kill()
		if !stopped {
			<-stopDone
		}
	}()
	proc, err := launcher.start(procCtx, binding)
	if err != nil {
		if remote {
			return "", remoteAcpStartFailure(err)
		}
		return "", "Could not start the local ACP CLI."
	}
	group := proc.pgid
	// A crash before this write leaves no process that saw an ACP request.
	if err := hooks.SetGroup(ctx, binding.ProcessGroup, group); err != nil {
		proc.stop(false)
		if remote {
			return "", "Could not save the ACP process record. No prompt was sent."
		}
		return "", "Could not save the local ACP process record. No prompt was sent."
	}
	p.out, p.in = proc.stdin, bufio.NewReader(proc.stdout)
	defer func() {
		idle.Stop()
		hooks.Revoke()
		var drained chan struct{}
		if procCtx.Err() == nil {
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
			_ = hooks.SetGroup(cleanup, group, 0)
		}
	}()
	if err := p.initialize(); err != nil {
		return "", acpSetupFailure(err, "The CLI did not initialize with ACP. Check the CLI and its login.", remote)
	}
	params, instructions := p.sessionParams(binding)
	id, nextID := binding.ExternalID, 2
	p.sessionID, p.onMetadata = id, hooks.OnMetadata
	if id != "" {
		err := p.resume(nextID, id, params, instructions, binding.InstructionsHash != "")
		nextID++
		_, rpcError := errors.AsType[acpRPCError](err)
		switch {
		case err == nil:
		case ctx.Err() != nil || acpErrorCode(err) == -32000 || errors.Is(err, errAcpPermission):
			return "", acpSetupFailure(err, "The CLI could not resume the original ACP session.", remote)
		case rpcError && (p.v1 || acpErrorCode(err) == -32002):
			if err := hooks.ReplaceSession(ctx, id); err != nil {
				return "", "Could not reserve a replacement ACP session."
			}
			id, p.sessionID, prompt.SeenInput = "", "", 0
			binding.InstructionsHash = ""
		case rpcError:
			return "", acpSetupFailure(err, "The CLI could not resume the original ACP session. No prompt was sent.", remote)
		default:
			if !errors.Is(err, outbound.ErrUnknown) && !errors.Is(err, outbound.ErrOffline) {
				if err := hooks.SetInput(ctx, 0); err != nil {
					return "", "Could not clear the ACP input record."
				}
			}
			return "", acpSetupFailure(err, "The CLI could not resume the original ACP session. No prompt was sent.", remote)
		}
	}
	if id == "" {
		if err := hooks.ClaimCreation(ctx); err != nil {
			return "", "Could not reserve the ACP session."
		}
		if err := p.callSession(nextID, "session/new", params); err != nil {
			return "", acpSetupFailure(err, errAcpCreation, remote)
		}
		nextID++
		id = p.sessionID
		if err := hooks.ConfirmCreation(ctx, id); err != nil {
			return "", "Could not save the ACP session. No prompt was sent."
		}
		// ACP v2 also resumes a new session to get its state without replay.
		if !p.v1 {
			if err := p.resume(nextID, id, params, instructions, false); err != nil {
				return "", acpSetupFailure(err, "The CLI could not resume the new ACP session. No prompt was sent.", remote)
			}
			nextID++
		}
		prompt.Text = prompt.Handoff()
	}
	if p.systemPrompt != acpSystemPromptNone && hooks.OnInstructions != nil {
		var hash string
		if instructions != "" {
			hash = acpInstructionsHash(instructions)
		}
		if hash != binding.InstructionsHash {
			hooks.OnInstructions(hash)
		}
	}
	if err := applyAcpConfigOptions(&p, &nextID, binding); err != nil {
		return "", acpSetupFailure(err, "ACP could not apply the selected model or mode.", remote)
	}
	if ctx.Err() != nil {
		return "", "The ACP request ended before Dex sent a prompt."
	}
	if hooks.Commands != nil && prompt.Text != prompt.InputText && strings.HasPrefix(prompt.InputText, "/") {
		word := strings.Fields(prompt.InputText)[0]
		if slices.ContainsFunc(hooks.Commands(), func(c ACPCommand) bool { return c.Name == word[1:] }) {
			return "", "Send a normal message first, then run " + word + ". The CLI must first receive the earlier messages."
		}
	}
	var delivered func()
	if p.systemPrompt == acpSystemPromptNone {
		if prefix, hash := acpInstructionPrefix(instructions, binding.InstructionsHash); hash != "" {
			if prompt.UserMessage && !strings.HasPrefix(strings.TrimSpace(prompt.InputText), "/") {
				prompt.Text = prefix + prompt.Text
				if hooks.OnInstructions != nil {
					delivered = func() { hooks.OnInstructions(hash) }
				}
			} else {
				// Keep the next normal input queued so it can carry the instructions.
				hooks.OnSteerable = nil
			}
		}
	}
	packet := map[string]any{"id": nextID, "method": "session/prompt", "params": map[string]any{
		"sessionId": id, "prompt": a.acpPromptContent(prompt, p.imagePrompt),
	}}
	p.writeMu.Lock()
	if err := hooks.SetInput(ctx, prompt.InputID); err != nil {
		p.writeMu.Unlock()
		return "", "Could not save the ACP input record. No prompt was sent."
	}
	prompted.Store(&id)
	// Stop kills the CLI at once if it ran before the store above. In that case no prompt was sent.
	if ctx.Err() != nil {
		p.writeMu.Unlock()
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = hooks.SetInput(cleanup, prompt.SeenInput)
		return "", "The ACP request ended before Dex sent a prompt."
	}
	// A failed write can still reach the CLI. Only an explicit rejection can restore the proof.
	safeFailure = false
	err = p.writeFrame(packet)
	p.writeMu.Unlock()
	if err != nil {
		return "", AcpUnknownOutcome
	}
	hooks.Log.InfoContext(ctx, "ACP prompt written", "v1", p.v1)
	if p.v1 && delivered != nil {
		// ACP v1 has no insertion acknowledgement. A complete write is the delivery boundary.
		delivered()
	}
	answer, failure, rejected, retryable := p.prompt(ctx, nextID, stream, hooks, delivered)
	idle.Stop()
	if ctx.Err() != nil && failure == "" {
		return "", AcpUnknownOutcome
	}
	if rejected {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := hooks.SetInput(cleanup, prompt.SeenInput); err != nil {
			return "", "The CLI rejected the ACP prompt. Dex could not restore the ACP input record."
		}
		safeFailure = retryable
	}
	return answer, failure
}

func (p *acpRPC) sessionParams(binding AcpBinding) (map[string]any, string) {
	servers := binding.MCPServers
	if !p.v1 && !p.mcpStdio {
		servers = nil
	}
	if servers == nil {
		servers = []AcpMCPServer{}
	}
	params := map[string]any{"cwd": binding.Cwd, "mcpServers": servers}
	note, shared := acpNoDexToolNote, ""
	if len(servers) != 0 {
		note, shared = acpToolRouting(binding.DexTools), binding.DexPrompt
	}
	switch filepath.Base(binding.Command) {
	case "claude-agent-acp", "claude-code-acp":
		disallowed := acpClaudeSchedules + " " + acpClaudeHostTools
		if len(servers) != 0 {
			disallowed = "Agent ListAgents SendMessage " + acpClaudeSchedules + " TaskStop " + acpClaudeHostTools
		}
		params["_meta"] = map[string]any{"claudeCode": map[string]any{
			"options": map[string]any{"disallowedTools": strings.Fields(disallowed)},
		}}
	}
	parts := []string{shared, strings.TrimSpace(binding.Instructions), note}
	instructions := strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), "\n\n")
	p.setSystemPrompt(params, instructions)
	return params, instructions
}

func acpToolRouting(tools []string) string {
	notes := []string{"Dex tools come from the Dex MCP server (named mcp__dex__<tool> when the CLI adds a prefix). " +
		"Do not use CLI built-in subagent, agent, swarm, workflow, timer, cron, or background-task tools. " +
		"Do not use Bash run_in_background. The CLI process ends with the turn."}
	has := func(name string) bool { return slices.Contains(tools, name) }
	if has("session_new") {
		delegation := []string{"session_new"}
		for _, name := range []string{"session_send", "session_fork"} {
			if has(name) {
				delegation = append(delegation, name)
			}
		}
		notes = append(notes, "Use "+strings.Join(delegation, ", ")+" for delegation.")
	}
	if has("process_start") {
		notes = append(notes, "Use process_start for background commands.")
	}
	if has("automation_create") || has("automation_list") {
		notes = append(notes, "Use Dex automation tools for schedules.")
	}
	if has("memory_read") {
		notes = append(notes, "Use memory_* for Bot memory.")
	}
	if has("skill_list") {
		notes = append(notes, "Use skill_* for Bot skills.")
	}
	return strings.Join(notes, " ")
}

const acpClearedInstructions = "The previous Bot Instructions no longer apply."

func (p *acpRPC) setSystemPrompt(params map[string]any, instructions string) {
	if instructions == "" {
		return
	}
	switch p.systemPrompt {
	case acpSystemPromptNone:
		return
	case acpSystemPromptV2:
		params["systemPrompt"] = map[string]any{"mode": "append", "content": []acpTextContent{{Type: "text", Text: instructions}}}
	case acpSystemPromptAntigravity:
		meta, _ := params["_meta"].(map[string]any)
		agy, _ := meta["antigravity"].(map[string]any)
		params["_meta"] = mapsWith(meta, "antigravity", mapsWith(agy, "systemPrompt", map[string]string{"append": instructions}))
	}
}

func mapsWith(m map[string]any, key string, value any) map[string]any {
	out := make(map[string]any, len(m)+1)
	maps.Copy(out, m)
	out[key] = value
	return out
}

func acpInstructionsHash(instructions string) string {
	sum := sha256.Sum256([]byte(instructions))
	return hex.EncodeToString(sum[:])
}

func acpInstructionPrefix(instructions, priorHash string) (prefix, hash string) {
	if instructions == "" && priorHash == "" {
		return "", ""
	}
	hash = acpInstructionsHash(instructions)
	if hash == priorHash {
		return "", ""
	}
	header := "[Bot Instructions]"
	if priorHash != "" {
		header = "[Updated Bot Instructions]"
		if instructions == "" {
			instructions = acpClearedInstructions
		}
	}
	return header + "\n" + instructions + "\n\n[User Message]\n", hash
}

func (p *acpRPC) resume(nextID int, id string, params map[string]any, instructions string, hadInstructions bool) error {
	resume := maps.Clone(params)
	resume["sessionId"] = id
	if hadInstructions && instructions == "" {
		p.setSystemPrompt(resume, acpClearedInstructions)
	}
	method := "session/resume"
	if p.loadSession {
		method = "session/load"
	}
	return p.callSession(nextID, method, resume)
}

type acpSessionResult struct {
	ID       string       `json:"sessionId"`
	Commands []ACPCommand `json:"availableCommands"`
	acpConfigState
}

type acpSessionUpdates struct {
	state       string
	config      acpConfigState
	acpMetadata AcpMetadata
}

func (p *acpRPC) callSession(id int, method string, params map[string]any) error {
	p.setup = make(map[string]*acpSessionUpdates)
	defer func() { p.setup = nil }()
	var result acpSessionResult
	if err := p.call(id, method, params, &result); err != nil {
		return err
	}
	sessionID := p.sessionID
	if method == "session/new" {
		if result.ID == "" || len(result.ID) > 4096 {
			return errAcpTransport
		}
		sessionID = result.ID
	}
	updates := p.setup[sessionID]
	v2Resume := method == "session/resume" && !p.v1
	if v2Resume {
		if updates == nil || updates.state != "idle" {
			return errAcpNotIdle
		}
		p.config = acpConfigState{}
	}
	p.sessionID = sessionID
	var metadata AcpMetadata
	if updates != nil {
		p.config.merge(updates.config, p.v1)
		metadata = updates.acpMetadata
	}
	// An explicit list in the response is authoritative. Some adapters only send updates.
	p.config.merge(result.acpConfigState, p.v1)
	if updates != nil && updates.config.modeID != "" && p.v1 {
		p.config.modeID = updates.config.modeID
	}
	metadata.Merge(acpNotification{Type: "available_commands_update", Commands: result.Commands}.metadata())
	if v2Resume && metadata.Commands == nil {
		// Neither the response nor a notification for this resume supplied commands.
		metadata.Commands = []ACPCommand{}
	}
	metadata.ProtocolVersion, metadata.ImagePrompt = p.protocolVersion, p.imagePrompt
	p.report(metadata, true)
	return nil
}

// observe keeps setup updates until the RPC identifies the session. It never keeps replayed messages.
func (p *acpRPC) observe(id string, u acpNotification) {
	metadata := u.metadata()
	if p.setup == nil {
		p.report(metadata, p.config.observe(u, p.v1))
		return
	}
	switch u.Type {
	case "config_option_update", "current_mode_update", "state_update", "available_commands_update", "usage_update":
		updates := p.setup[id]
		if updates == nil {
			if len(p.setup) >= 4 {
				return
			}
			updates = new(acpSessionUpdates)
			p.setup[id] = updates
		}
		if u.Type == "state_update" {
			updates.state = u.State
		}
		updates.config.observe(u, p.v1)
		updates.acpMetadata.Merge(metadata)
	}
}

func (p *acpRPC) report(metadata AcpMetadata, configChanged bool) {
	if p.onMetadata == nil {
		return
	}
	if configChanged {
		metadata.Config = new(p.currentConfig())
	}
	if metadata.ProtocolVersion != 0 || metadata.Usage != nil || metadata.Commands != nil || metadata.Config != nil {
		p.onMetadata(metadata)
	}
}

func (p *acpRPC) currentConfig() AcpCurrentConfig {
	return AcpCurrentConfig{ModelID: p.config.option("model", p.v1).current(), Mode: p.config.option("mode", p.v1).current()}
}

type acpConfigState struct {
	ConfigOptions []acpConfigOption `json:"configOptions"`
	Models        *struct {
		Current   string `json:"currentModelId"`
		Available []struct {
			ID          string `json:"modelId"`
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"availableModels"`
	} `json:"models"`
	Modes *struct {
		Current   string `json:"currentModeId"`
		Available []struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"availableModes"`
	} `json:"modes"`
	modeID string
}

func (s *acpConfigState) merge(next acpConfigState, v1 bool) {
	if next.ConfigOptions != nil {
		s.ConfigOptions = next.ConfigOptions
		if acpOption(next.ConfigOptions, "mode", v1).ID != "" {
			s.modeID = ""
		}
	}
	if next.Models != nil {
		s.Models = next.Models
	}
	if next.Modes != nil {
		s.Modes = next.Modes
		s.modeID = ""
	}
	if next.modeID != "" {
		s.modeID = next.modeID
	}
}

func (s *acpConfigState) observe(u acpNotification, v1 bool) bool {
	switch {
	case u.Type == "config_option_update" && u.ConfigOptions != nil:
		s.merge(acpConfigState{ConfigOptions: u.ConfigOptions}, v1)
	case u.Type == "current_mode_update" && u.CurrentModeID != "":
		s.modeID = u.CurrentModeID
	default:
		return false
	}
	return true
}

func (s acpConfigState) option(category string, v1 bool) acpConfigOption {
	opt := acpOption(s.ConfigOptions, category, v1)
	if opt.ID == "" && v1 {
		switch {
		case category == "model" && s.Models != nil:
			opt.Type, opt.reportedValue = "select", s.Models.Current
			for _, model := range s.Models.Available {
				opt.Options = append(opt.Options, acpChoice{Value: model.ID, Name: model.Name, Description: model.Description})
			}
		case category == "mode" && s.Modes != nil:
			opt.Type, opt.reportedValue = "select", s.Modes.Current
			for _, mode := range s.Modes.Available {
				opt.Options = append(opt.Options, acpChoice{Value: mode.ID, Name: mode.Name, Description: mode.Description})
			}
		}
	}
	if category == "mode" && s.modeID != "" {
		opt.reportedValue = s.modeID
	}
	return opt
}

type acpConfigOption struct {
	ID            string         `json:"configId"`
	V1ID          jsontext.Value `json:"id"`
	Type          string         `json:"type"`
	Category      string         `json:"category"`
	CurrentValue  jsontext.Value `json:"currentValue"`
	Options       []acpChoice    `json:"options"`
	reportedValue string
}

func (opt acpConfigOption) current() string {
	if opt.reportedValue != "" {
		return opt.reportedValue
	}
	var value string
	if opt.CurrentValue.Kind() == '"' {
		_ = json.Unmarshal(opt.CurrentValue, &value)
	}
	return value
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

func applyAcpConfigOptions(p *acpRPC, nextID *int, binding AcpBinding) error {
	for _, selection := range []struct{ category, value string }{
		{"model", binding.ModelID}, {"thought_level", binding.ThinkingLevel}, {"mode", binding.Mode},
	} {
		if selection.value == "" {
			continue
		}
		opt := p.config.option(selection.category, p.v1)
		if opt.current() == selection.value || (opt.Type == "" && selection.category == "model" && selection.value == "default") {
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
		method := "session/set_config_option"
		params := map[string]any{"sessionId": p.sessionID}
		switch {
		case opt.ID != "":
			params["configId"], params["type"], params["value"] = opt.ID, "id", selection.value
		case selection.category == "model":
			method, params["modelId"] = "session/set_model", selection.value
		case selection.category == "mode":
			method, params["modeId"] = "session/set_mode", selection.value
		}
		var result acpConfigState
		if err := p.call(*nextID, method, params, &result); err != nil {
			return err
		}
		*nextID++
		// A model change can change the available values for other options.
		p.config.merge(result, p.v1)
	}
	return nil
}

func acpSetupFailure(err error, fallback string, remote bool) string {
	if acpErrorCode(err) == -32000 {
		return acpLoginMessage(remote) + " Then send a new message."
	}
	return acpFailure(err, fallback)
}

func acpFailure(err error, fallback string) string {
	switch {
	case errors.Is(err, errAcpPermission):
		return "The ACP CLI requested permission. Dex denied it because this session cannot ask the owner for approval."
	case errors.Is(err, errAcpVersion):
		return acpUpgrade
	case errors.Is(err, errAcpChoice):
		return err.Error()
	case errors.Is(err, errAcpNotIdle):
		return "The CLI session is not idle yet."
	default:
		return fallback
	}
}

type acpRPC struct {
	in      *bufio.Reader
	out     io.Writer
	writeMu sync.Mutex
	ctx     context.Context
	onLine  func()
	cancel  context.CancelFunc
	acpCapabilities
	loadSession bool
	autoApprove bool
	sessionID   string
	config      acpConfigState
	setup       map[string]*acpSessionUpdates
	onMetadata  func(AcpMetadata)
	lastType    string
	lastAt      time.Time
	tools       map[string]*acpToolOutput // foreground prompt state, read loop only

	// writeMu guards steer admission and the input that the CLI has not inserted yet.
	steerID       int
	steerRequest  string
	steerClosed   bool
	steerDisabled bool
	onSteer       func(id string, inserted bool) (done bool)
	interactions  acpInteractions
}

// steer sends another prompt during active work. An ACP v2 CLI must insert it now or hold it
// until the work ends. Holding writeMu keeps the prompt from following session/cancel.
func (p *acpRPC) steer(promptID int) AcpSteer {
	return func(requestID, text string, claim func() error) error {
		p.writeMu.Lock()
		defer p.writeMu.Unlock()
		if p.steerRequest != "" || p.steerClosed || p.steerDisabled || p.ctx.Err() != nil {
			return nil
		}
		if err := claim(); err != nil {
			return err
		}
		p.steerID = max(p.steerID, promptID) + 1
		p.steerRequest = requestID
		return p.writeFrame(map[string]any{"id": p.steerID, "method": "session/prompt", "params": map[string]any{
			"sessionId": p.sessionID, "prompt": []map[string]string{{"type": "text", "text": text}},
		}})
	}
}

// takeSteer returns the waiting input. An empty ID matches its user message, which can precede the response.
func (p *acpRPC) takeSteer(id string) string {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if id != "" && id != strconv.Itoa(p.steerID) {
		return ""
	}
	request := p.steerRequest
	p.steerRequest = ""
	return request
}

// closeSteer reports whether the prompt can end. A waiting input keeps it open.
func (p *acpRPC) closeSteer() bool {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	p.steerClosed = p.steerRequest == ""
	return p.steerClosed
}

// saw records the last CLI message before Stop or the idle limit for the turn log.
// The CLI controls the type, so the log keeps only known values.
func (p *acpRPC) saw(kind string) {
	if p.ctx.Err() != nil {
		return
	}
	switch kind {
	case "response", "session/request_permission", "state_update", "agent_message", "agent_message_chunk",
		"agent_thought", "agent_thought_chunk", "tool_call", "tool_call_update", "tool_call_content_chunk", "usage_update":
	default:
		kind = "other"
	}
	p.lastType, p.lastAt = kind, time.Now()
}

func acpOutcome(ctx context.Context, failure string) string {
	switch {
	case failure == "":
		return "done"
	case failure == acpIdleLimitMessage:
		return "idle_limit"
	case ctx.Err() != nil:
		return "stopped"
	case failure == acpPromptError:
		return "cli_error"
	case failure == AcpUnknownOutcome:
		return "unknown"
	default:
		return "failed"
	}
}

type acpSystemPromptMode uint8

const (
	acpSystemPromptNone acpSystemPromptMode = iota
	acpSystemPromptV2
	acpSystemPromptAntigravity
)

type acpCapabilities struct {
	protocolVersion int
	v1              bool
	imagePrompt     bool
	systemPrompt    acpSystemPromptMode
	mcpStdio        bool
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
	caps := map[string]any{}
	if p.interactions.onRequest != nil {
		caps["elicitation"] = map[string]any{"form": struct{}{}, "url": struct{}{}}
	}
	params := map[string]any{
		"protocolVersion": 2, "capabilities": caps, "info": info,
		"clientCapabilities": caps, "clientInfo": info,
	}
	if err := p.call(1, "initialize", params, &hello); err != nil {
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
			Meta        jsontext.Value `json:"_meta"`
			LoadSession bool           `json:"loadSession"`
			Prompt      struct {
				Image bool `json:"image"`
			} `json:"promptCapabilities"`
		}
		if json.Unmarshal(hello.AgentCaps, &caps) == nil {
			resume := caps.Session.Resume.Kind() == '{'
			if resume || caps.LoadSession {
				p.acpCapabilities = acpCapabilities{protocolVersion: 1, v1: true, imagePrompt: caps.Prompt.Image}
				if acpAntigravityPrompt(caps.Meta) {
					p.systemPrompt = acpSystemPromptAntigravity
				}
				p.loadSession = !resume
				return nil
			}
		}
	case 2:
		var caps struct {
			Prompt struct {
				Image jsontext.Value `json:"image"`
			} `json:"prompt"`
			SystemPrompt jsontext.Value `json:"systemPrompt"`
			MCP          struct {
				Stdio jsontext.Value `json:"stdio"`
			} `json:"mcp"`
		}
		if hello.Caps.Session.Kind() == '{' && json.Unmarshal(hello.Caps.Session, &caps) == nil {
			p.acpCapabilities = acpCapabilities{
				protocolVersion: 2,
				imagePrompt:     caps.Prompt.Image.Kind() == '{',
				mcpStdio:        caps.MCP.Stdio.Kind() == '{',
			}
			if caps.SystemPrompt.Kind() == '{' {
				p.systemPrompt = acpSystemPromptV2
			}
			return nil
		}
	}
	return errAcpVersion
}

func acpAntigravityPrompt(raw jsontext.Value) bool {
	var meta struct {
		Antigravity struct {
			SystemPrompt struct {
				Append bool `json:"append"`
			} `json:"systemPrompt"`
		} `json:"antigravity"`
	}
	return raw.Kind() == '{' && json.Unmarshal(raw, &meta) == nil && meta.Antigravity.SystemPrompt.Append
}

const acpTextLimit = 256 << 10
const acpToolFieldLimit = 32 << 10

func (p *acpRPC) prompt(ctx context.Context, requestID int, stream AcpStream, hooks AcpTurnHooks, delivered func()) (answer, failure string, rejected, retryable bool) {
	if p.interactions.onRequest != nil {
		prompt, cancel := context.WithCancel(ctx)
		p.interactions.start = func(id jsontext.Value, elicitationID string, interaction AcpInteraction) {
			p.startInteraction(prompt, id, elicitationID, interaction)
		}
		defer cancel()
	}
	var accepted, inserted, active, ended, steerable, reportedWork bool
	var reason string
	var visible strings.Builder
	done := func() bool {
		if accepted && active && !steerable && !p.steerDisabled && hooks.OnSteerable != nil {
			steerable = true
			hooks.OnSteerable(p.steer(requestID))
		}
		return accepted && ended && p.closeSteer()
	}
	p.onSteer = func(id string, inserted bool) bool {
		request := p.takeSteer(id)
		switch {
		case request == "":
			return false
		case !inserted:
			hooks.OnRejected(request)
		case p.ctx.Err() == nil:
			ended = false // An earlier idle state ended the work before this input.
			hooks.OnInserted(request, visible.String())
			visible.Reset()
		}
		return done()
	}
	messages := acpMessages{left: acpTextLimit, shown: map[string]*strings.Builder{}}
	thoughts := acpMessages{left: acpTextLimit, shown: map[string]*strings.Builder{}}
	p.tools = make(map[string]*acpToolOutput)
	defer func() { p.tools = nil }()
	err := p.receive(requestID, func(raw jsontext.Value) (bool, error) {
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
			if delivered != nil {
				delivered()
				delivered = nil
			}
		}
		return done(), nil
	}, func(u acpNotification, denied bool) bool {
		if !denied && (u.Type == "user_message" || u.Type == "user_message_chunk") {
			if !accepted && u.MessageID != "" {
				inserted = true
			}
			return p.onSteer("", true)
		}
		if ended {
			return false // Later updates may be background work.
		}
		if !p.v1 && u.Type == "state_update" {
			switch u.State {
			case "running", "requires_action":
				active = true
			case "idle":
				if active || (p.ctx.Err() != nil && u.StopReason == "cancelled") {
					ended, reason = true, u.StopReason
				}
			}
			return done()
		}
		if denied || p.ctx.Err() != nil {
			return false // Keep waiting for the end without showing more output.
		}
		if p.v1 && u.MessageID == "" && (u.Type == "agent_message_chunk" || u.Type == "agent_thought_chunk") {
			u.MessageID = "v1"
		}
		var delta string
		switch u.Type {
		case "compaction_update":
			if !p.v1 && u.CompactionID != "" && len(u.CompactionID) <= 4096 {
				reportedWork = true
				if stream.OnCompaction != nil {
					var detail *string
					if u.Error.Kind() == '"' {
						_ = json.Unmarshal(u.Error, &detail)
					}
					stream.OnCompaction(AcpCompactionUpdate{ID: u.CompactionID, Status: u.Status, Error: detail})
				}
				switch u.Status {
				case "in_progress", "completed", "failed", "cancelled":
					hooks.Log.DebugContext(p.ctx, "ACP compaction", "status", u.Status)
				}
			}
		case "config_option_update", "current_mode_update":
			config := p.currentConfig()
			if u.Type == "current_mode_update" {
				config = AcpCurrentConfig{Mode: u.CurrentModeID}
			}
			if hooks.AllowSteerConfig != nil && !hooks.AllowSteerConfig(config) {
				p.writeMu.Lock()
				p.steerDisabled = true
				p.writeMu.Unlock()
			}
		case "agent_message", "agent_message_chunk":
			reportedWork = true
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
			reportedWork = true
			if stream.OnThinking != nil {
				delta = thoughts.update(u, "\n[ACP thinking cut at 256 KiB.]")
				if delta != "" {
					stream.OnThinking(delta)
				}
			}
		case "plan", "plan_update", "plan_removed":
			reportedWork = true
			if stream.OnTool != nil {
				if update, ok := u.planUpdate(p.v1); ok {
					stream.OnTool(update)
				}
			}
		case "notice":
			// Notices are transient. Do not put CLI text in logs or the transcript.
			hooks.Log.DebugContext(p.ctx, "ACP notice")
		case "tool_call", "tool_call_update", "tool_call_content_chunk":
			reportedWork = true
			if u.ID != "" && len(u.ID) <= 4096 && (stream.OnTool != nil || p.interactions.start != nil) {
				out := p.tools[u.ID]
				if out == nil {
					out = new(acpToolOutput)
					p.tools[u.ID] = out
				}
				if p.interactions.start != nil && u.Type != "tool_call_content_chunk" {
					out.permission.merge(acpPermissionToolCall{
						Title: u.Title, Name: u.Name, Kind: u.Kind, RawInput: u.RawInput, Locations: u.Locations,
					})
				}
				if stream.OnTool != nil {
					stream.OnTool(u.toolUpdate(out))
				}
			}
		}
		return false
	})
	if _, ok := errors.AsType[acpRPCError](err); ok {
		if p.v1 {
			return "", acpPromptError, false, false
		}
		if accepted || inserted {
			return "", AcpUnknownOutcome, false, false
		}
		// A hook can change the project before the CLI inserts the user message.
		return "", "The CLI rejected the ACP prompt. The prompt was not inserted.", true, !active && !reportedWork && !p.interactions.requested
	}
	if err != nil {
		return "", acpFailure(err, AcpUnknownOutcome), false, false
	}
	if reason == "" {
		return "", "The ACP turn ended with no stop reason.", false, false
	}
	if reason != "end_turn" {
		return "", fmt.Sprintf("The ACP turn ended with stop reason %q.", acpPrefix(reason, 64)), false, false
	}
	return visible.String(), "", false, false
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
	Text string `json:"text"`
	Type string `json:"type"`
}

// AcpCompactionUpdate is a patch for a CLI-owned compaction, not a Dex context boundary.
type AcpCompactionUpdate struct {
	ID, Status string
	Error      *string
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
	Locations     jsontext.Value    `json:"locations"`
	Plan          acpPlan           `json:"plan"`
	PlanID        string            `json:"planId"`
	PlanEntries   []acpPlanEntry    `json:"entries"`
	ConfigOptions []acpConfigOption `json:"configOptions"`
	CurrentModeID string            `json:"currentModeId"`
	Commands      []ACPCommand      `json:"availableCommands"`
	ACPUsage
	CompactionID string         `json:"compactionId"`
	Error        jsontext.Value `json:"error"`
	Cost         jsontext.Value `json:"cost"`
}

func acpSessionUpdate(raw jsontext.Value) (string, acpNotification) {
	var notice struct {
		ID     string          `json:"sessionId"`
		Update acpNotification `json:"update"`
	}
	if json.Unmarshal(raw, &notice) != nil || len(notice.ID) > 4096 {
		return "", acpNotification{}
	}
	return notice.ID, notice.Update
}

type acpToolLocation struct {
	Path string `json:"path"`
	Line int64  `json:"line"`
}

func (u acpNotification) toolUpdate(out *acpToolOutput) (update AcpToolUpdate) {
	priorLocation := out.primaryLocation()
	defer func() {
		if location := out.primaryLocation(); location != priorLocation {
			update.location = new(location)
		}
	}()
	var locations []acpToolLocation
	if len(u.Locations) != 0 && json.Unmarshal(u.Locations, &locations) == nil {
		out.location = acpToolLocation{}
		for _, loc := range locations {
			if loc.Path != "" {
				out.location = acpToolLocation{Path: acpPrefix(loc.Path, 4096), Line: max(0, loc.Line)}
				break
			}
		}
	}
	update = AcpToolUpdate{
		ID: u.ID, Title: acpPrefix(u.Title, 1024), Name: acpPrefix(u.Name, 1024),
		Kind: acpPrefix(u.Kind, 64), Status: acpPrefix(u.Status, 64),
	}
	if len(u.RawInput) > acpToolFieldLimit {
		update.Input = "[ACP tool input cut at 32 KiB.]"
	} else if len(u.RawInput) > 0 {
		_ = json.Unmarshal(u.RawInput, &update.Input)
	}
	if u.Type == "tool_call_content_chunk" {
		var block acpToolContent
		if json.Unmarshal(u.Content, &block) == nil {
			out.recordDiffPath(block)
			previousLen := out.content.Len()
			if previousLen < acpToolFieldLimit {
				block.appendTo(out)
			}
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
			out.diffPath = ""
			full := false
			for _, block := range blocks {
				out.recordDiffPath(block)
				if !full {
					full = !block.appendTo(out)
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
		Operation string `json:"operation"`
		Path      string `json:"path"`
		OldPath   string `json:"oldPath"`
	} `json:"changes"`
	Patch struct {
		Format string `json:"format"`
		Text   string `json:"text"`
	} `json:"patch"`
	Path       string  `json:"path"`
	OldText    *string `json:"oldText"`
	NewText    *string `json:"newText"`
	TerminalID string  `json:"terminalId"`
}

func (block acpToolContent) appendTo(out *acpToolOutput) bool {
	switch block.Type {
	case "content":
		if block.Content.Type == "text" {
			return out.append(block.Content.Text, true)
		}
	case "diff":
		return block.appendDiff(out)
	case "terminal":
		if block.TerminalID != "" {
			return out.append("Terminal: "+acpPrefix(block.TerminalID, acpToolFieldLimit), false)
		}
	}
	return true
}

type acpToolOutput struct {
	content    strings.Builder
	raw        string
	lastText   bool
	location   acpToolLocation
	diffPath   string
	permission acpPermissionToolState
}

func (out *acpToolOutput) primaryLocation() acpToolLocation {
	if out.location.Path != "" {
		return out.location
	}
	return acpToolLocation{Path: out.diffPath}
}

func (out *acpToolOutput) recordDiffPath(block acpToolContent) {
	if block.Type != "diff" || out.diffPath != "" {
		return
	}
	var path string
	if block.OldText != nil || block.NewText != nil {
		path = block.Path
	}
	if path == "" {
		for _, change := range block.Changes {
			if change.Path != "" {
				path = change.Path
				break
			}
		}
	}
	out.diffPath = acpPrefix(path, 4096)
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

func (p *acpRPC) write(packet map[string]any) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return p.writeFrame(packet)
}

func (p *acpRPC) writeFrame(packet map[string]any) error {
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

func (p *acpRPC) call(id int, method string, params map[string]any, result any) error {
	if err := p.write(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return errors.Join(errAcpTransport, err)
	}
	return p.receive(id, func(raw jsontext.Value) (bool, error) {
		if raw.Kind() != '{' {
			return false, errAcpTransport
		}
		if err := json.Unmarshal(raw, result); err != nil {
			return false, errors.Join(errAcpTransport, err)
		}
		return true, nil
	}, nil)
}

// A prompt can finish on a response or on a notification. Other calls finish
// on their response. Both paths handle agent requests while waiting.
func (p *acpRPC) receive(id int, result func(jsontext.Value) (bool, error), update func(acpNotification, bool) bool) error {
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
		if p.onLine != nil {
			p.onLine()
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
		p.saw(cmp.Or(packet.Method, "response"))
		if packet.Method == "" {
			if result == nil || string(packet.ID) != strconv.Itoa(id) {
				if denied == nil && p.onSteer != nil && len(packet.ID) != 0 && p.onSteer(string(packet.ID), len(packet.Error) == 0) {
					return nil
				}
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
			if packet.Method == "$/cancel_request" || packet.Method == "elicitation/complete" {
				p.cancelInteraction(packet.Method, packet.Params)
			}
			if packet.Method == "session/update" && (p.sessionID != "" || p.setup != nil) {
				sessionID, u := acpSessionUpdate(packet.Params)
				if sessionID == "" || (p.sessionID != "" && sessionID != p.sessionID) {
					continue
				}
				p.saw(u.Type)
				if denied == nil {
					p.observe(sessionID, u)
				}
				if update != nil && update(u, denied != nil) {
					if denied != nil {
						return errAcpPermission
					}
					return nil
				}
			}
			continue
		}
		if packet.ID.Kind() != '"' && packet.ID.Kind() != '0' {
			continue
		}
		if packet.Method == "session/request_permission" || packet.Method == "elicitation/create" {
			err := p.interactionRequest(packet.ID, packet.Method, packet.Params, denied != nil, func() {
				if denied == nil {
					denied = time.AfterFunc(3*time.Second, p.cancel)
				}
			})
			if err != nil {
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

package engine

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/internal/cliproc"
	"github.com/vaayne/dex/internal/dexoar"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
)

func oarError(message, detail string, b CLIBinding) string {
	if bridge := b.bridge; bridge != nil {
		detail = strings.ReplaceAll(detail, bridge.url, "[redacted]")
		detail = strings.ReplaceAll(detail, bridge.token, "[redacted]")
	}
	if len(detail) > cliErrorDetailLimit {
		detail = detail[len(detail)-cliErrorDetailLimit:]
	}
	if s := cliSanitizeError(detail); s != "" {
		return message + ": " + s
	}
	return message
}

type oarBridgeMode string

const (
	oarStdio     oarBridgeMode = "stdio"
	oarTokenFile oarBridgeMode = "token-file"
	oarHTTP      oarBridgeMode = "http"
)

func (c oarCapabilities) bridgeMode(b CLIBinding) oarBridgeMode {
	if b.bridge == nil || c.refuses("mcpServers") {
		return ""
	}
	if slices.Contains(c.MCPTransports, "stdio") {
		if c.refuses("mcpServerCredentials") {
			return oarTokenFile
		}
		return oarStdio
	}
	if !c.refuses("mcpServerCredentials") && slices.Contains(c.MCPTransports, "http") {
		return oarHTTP
	}
	return ""
}

func writeCLIFile(ctx context.Context, remote *outbound.Client, name string, data []byte) error {
	if remote == nil {
		return os.WriteFile(name, data, 0o600)
	}
	return remote.Call(ctx, outbound.MethodWrite, &outbound.WriteParams{Path: name, Data: data, Private: true}, nil)
}

func (a *Bots) oarEffort(target *CLITarget) string {
	effort := target.ThinkingLevel
	if effort == "off" {
		model := a.Catalog.Models.GetModel(target.Model.Provider, target.Model.ModelID)
		if model == nil || model.ThinkingLevelMap[ai.ThinkingOff] == nil {
			return ""
		}
	}
	return effort
}

func prepareOARPrompt(b CLIBinding, p CLIPrompt, caps oarCapabilities, mode oarBridgeMode) (text, instructions, hash, fpInstructionsHash string) {
	if mode == "" {
		p.Request.Text += p.OfflineSuffix
	} else {
		p.Request.Text += p.ToolSuffix
	}
	history := p.History
	if b.ExternalID != "" {
		history = p.Missed
	}
	text = history.Prompt(p.Request)
	instructions = b.cliInstructions(p.Request.Target.Instructions, mode != "")
	// The instructions always include either bridge routing or the no-tools note.
	next := cliInstructionsHash(instructions)
	if !caps.refuses("appendSystemPrompt") {
		fpInstructionsHash = next
		if next != b.InstructionsHash {
			hash = next
		}
	} else if next != b.InstructionsHash && !p.Request.slashCommand() {
		header := "[Bot Instructions]"
		if b.InstructionsHash != "" {
			header = "[Updated Bot Instructions]"
		}
		if text == p.Request.Text {
			text = p.Request.inputHeader() + text
		}
		text = header + "\n" + instructions + "\n" + text
		hash = next
	}
	return text, instructions, hash, fpInstructionsHash
}

func marshalOARMCPServers(ctx context.Context, b CLIBinding, mode oarBridgeMode, tokenDir string) ([]byte, error) {
	bridge := b.bridge
	server := map[string]any{"name": "dex"}
	switch mode {
	case oarStdio:
		server["command"], server["args"] = bridge.command, []string{cliproc.CLIMCPBridge}
		server["env"] = map[string]string{"DEX_MCP_URL": bridge.url, "DEX_MCP_TOKEN": bridge.token}
	case oarTokenFile:
		tokenPath := path.Join(tokenDir, "token")
		if err := writeCLIFile(ctx, b.remote, tokenPath, []byte(bridge.token)); err != nil {
			return nil, err
		}
		server["command"], server["args"] = bridge.command, []string{cliproc.CLIMCPBridge, "--url", bridge.url, "--token-file", tokenPath}
	case oarHTTP:
		server["type"], server["url"] = "http", bridge.url
		server["headers"] = map[string]string{"Authorization": "Bearer " + bridge.token}
	}
	return json.Marshal([]map[string]any{server})
}

func replaceOARSessionOnFailure(ctx context.Context, h CLITurnHooks, b CLIBinding, rootSession string, failure *string) {
	if *failure == "" || *failure == oarResumeRefused {
		return
	}
	// Invalidate a possibly modified session, even on cancellation.
	if id := cmp.Or(b.ExternalID, rootSession); id != "" {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := h.ReplaceSession(clean, id); err != nil {
			*failure += " Could not reset the OAR session."
		}
	}
}

func (a *Bots) promptOAR(ctx context.Context, b CLIBinding, p CLIPrompt, stream CLIStream, h CLITurnHooks) (answer, failure string) {
	if h.Authorize != nil {
		if err := h.Authorize(ctx); err != nil {
			return "", err.Error()
		}
	}
	var caps oarCapabilities
	var err error
	if p.Request.AccountGrant != "" {
		// The same Runner ID can acquire a different connection after pairing.
		caps, err = a.Catalog.dexOARInstallation(ctx, b, nil)
	} else {
		caps, err = a.Catalog.oarCapabilities(ctx, b, p.Request.Target.Model.Provider)
	}
	if err != nil {
		return "", err.Error()
	}
	mode := caps.bridgeMode(b)
	hostBridge := b.bridge != nil && b.bridge.allowHostBridge
	if p.Request.AccountGrant != "" && !hostBridge && mode == oarTokenFile {
		mode = ""
	}
	if p.Request.AccountGrant != "" && !hostBridge && b.RunnerID != runner.LocalID {
		// Remote non-admin account turns use HTTP without writing a credential on the Runner.
		mode = ""
		if b.bridge != nil && !caps.refuses("mcpServers") && !caps.refuses("mcpServerCredentials") && slices.Contains(caps.MCPTransports, "http") {
			mode = oarHTTP
		}
	}
	if mode == oarTokenFile && b.remote != nil && !b.remote.Info().HasCapability(outbound.CapCLIMCPFile) {
		if b.project.Remote {
			return "", fmt.Sprintf("Update dex-agent on the CLI Runner to use the Dex MCP bridge for Runner %s.", b.project.RunnerID)
		}
		mode = ""
	}
	if b.project.Remote && mode == "" {
		return "", fmt.Sprintf("This model needs the Dex MCP bridge to work on Runner %s.", b.project.RunnerID)
	}
	var api *dexoar.API
	var conn any
	if b.remote != nil {
		api, conn = b.remote.DexOAR(), b.remote
	} else {
		api, conn, err = a.Catalog.dexOARConn(ctx, b.RunnerID)
		if err != nil {
			return "", dexOARUserError(err, false).Error()
		}
	}
	if b.ExternalID != "" {
		if caps.canResume(b.ExternalID) {
			answer, failure = a.runDexOAR(ctx, api, conn, b, p, stream, h, caps, mode)
			if failure != oarResumeRefused {
				return answer, failure
			}
		}
		if err := h.ReplaceSession(ctx, b.ExternalID); err != nil {
			return "", "Could not reset the OAR session."
		}
		b.ExternalID, b.InstructionsHash = "", ""
	}
	return a.runDexOAR(ctx, api, conn, b, p, stream, h, caps, mode)
}

// OAR rejects blank, flag-like and NUL-containing session IDs.
func (c oarCapabilities) canResume(id string) bool {
	return !c.refuses("resume") && strings.TrimSpace(id) != "" && !strings.HasPrefix(id, "-") && !strings.ContainsRune(id, 0)
}

const oarResumeRefused = "OAR refused to open the saved session."

type oarOutcome struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
}

type oarRun struct {
	stream               CLIStream
	hooks                CLITurnHooks
	rootSession          string
	finished             bool
	failed               string
	parts                []*oarText
	phases               map[string]string
	sawTool              bool
	afterTool, textBytes int
	inputs               map[string]string
}

type oarText struct {
	id, phase string
	text      strings.Builder
}

// OAR can report a message's phase after its last text delta. Keep the
// streamed text intact and select the reply only when the turn ends.
func (r *oarRun) reply() string {
	var final, fallback strings.Builder
	// Without a phase, a message ID can join text across a tool call.
	// Do not split ordinary multi-message answers when no tool ran.
	var lastID string
	if r.sawTool && r.afterTool < len(r.parts) {
		lastID = r.parts[len(r.parts)-1].id
	}
	for i, part := range r.parts {
		phase := part.phase
		if part.id != "" {
			phase = r.phases[part.id]
		}
		include := i >= r.afterTool
		if lastID != "" {
			include = part.id == lastID
		}
		if phase == "final_answer" {
			final.WriteString(part.text.String())
		} else if phase != "commentary" && include {
			fallback.WriteString(part.text.String())
		}
	}
	if final.Len() > 0 {
		return final.String()
	}
	// An explicitly empty final message must not expose unphased progress.
	for _, phase := range r.phases {
		if phase == "final_answer" {
			return ""
		}
	}
	return fallback.String()
}

func (r *oarRun) event(kind string, raw jsontext.Value) error {
	switch kind {
	case "text_delta":
		var e struct {
			ID    string `json:"messageId"`
			Phase string `json:"phase"`
			Text  string `json:"text"`
		}
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		if e.ID != "" && e.Phase != "" {
			if r.phases == nil {
				r.phases = make(map[string]string)
			}
			r.phases[e.ID] = e.Phase
		}
		delta := cliPrefix(e.Text, cliTextLimit-r.textBytes)
		n := len(r.parts)
		if delta == "" {
			if e.ID == "" && e.Phase != "" && n > r.afterTool && r.parts[n-1].id == "" {
				r.parts[n-1].phase = e.Phase
			}
			return nil
		}
		if n == r.afterTool || r.parts[n-1].id != e.ID || r.parts[n-1].phase != e.Phase {
			r.parts = append(r.parts, &oarText{id: e.ID, phase: e.Phase})
		}
		r.parts[len(r.parts)-1].text.WriteString(delta)
		r.textBytes += len(delta)
		if r.stream.OnText != nil {
			r.stream.OnText(delta)
		}
	case "reasoning":
		var e struct {
			Content struct {
				Kind string `json:"kind"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		if e.Content.Kind == "text" && r.stream.OnThinking != nil {
			r.stream.OnThinking(e.Content.Text)
		}
	case "tool_call_started", "tool_call_input", "tool_call_input_delta", "tool_call_ended":
		if kind == "tool_call_started" {
			r.sawTool = true
			r.afterTool = len(r.parts)
		}
		return r.tool(kind, raw)
	case "turn_ended":
		var e struct {
			Outcome oarOutcome `json:"outcome"`
		}
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		if e.Outcome.Kind != "completed" {
			r.failed = cmp.Or(e.Outcome.Reason, e.Outcome.Kind)
		}
	case "usage":
		var e struct {
			Usage struct {
				Tokens  *ai.Usage `json:"tokens"`
				Total   *ai.Usage `json:"total"`
				Context struct {
					Tokens *int64 `json:"tokens"`
					Window int64  `json:"contextWindow"`
				} `json:"context"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		if u := cmp.Or(e.Usage.Total, e.Usage.Tokens); u != nil && r.stream.OnUsage != nil {
			u.TotalTokens = u.Input + u.Output
			u.Input = max(0, u.Input-u.CacheRead-u.CacheWrite)
			r.stream.OnUsage(*u)
		}
		if c := e.Usage.Context; c.Window > 0 && c.Tokens != nil && r.hooks.OnContextUsage != nil {
			r.hooks.OnContextUsage(CLIUsage{Used: *c.Tokens, Size: c.Window})
		}
	}
	return nil
}

func (r *oarRun) tool(kind string, raw jsontext.Value) error {
	if r.stream.OnTool == nil {
		return nil
	}
	var e struct {
		ID      string           `json:"callId"`
		Tool    string           `json:"tool"`
		Server  string           `json:"server"`
		Name    string           `json:"toolName"`
		Input   string           `json:"input"`
		Delta   string           `json:"delta"`
		Result  string           `json:"result"`
		Content []cliTextContent `json:"content"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		return err
	}
	update := CLIToolUpdate{ID: e.ID}
	switch kind {
	case "tool_call_started":
		update.Status, update.Name = "in_progress", e.Tool
		if e.Server == "dex" && e.Name != "" {
			update.Name = cliDexToolPrefix + e.Name
		}
	case "tool_call_input_delta":
		e.Input = cliPrefix(r.inputs[e.ID]+e.Delta, cliToolFieldLimit)
		r.inputs[e.ID] = e.Input
	case "tool_call_input":
		delete(r.inputs, e.ID)
	case "tool_call_ended":
		delete(r.inputs, e.ID)
		update.Status = "completed"
		if e.Result == "failed" {
			update.Status = "failed"
		}
		var output strings.Builder
		for _, part := range e.Content {
			if part.Type == "text" {
				output.WriteString(cliPrefix(part.Text, cliToolFieldLimit-output.Len()))
			}
		}
		if len(e.Content) > 0 {
			update.Output = new(output.String())
		}
	}
	if e.Input != "" {
		var args map[string]any
		switch {
		case len(e.Input) <= cliToolFieldLimit && json.Unmarshal([]byte(e.Input), &args) == nil:
			update.Input = args
		case kind != "tool_call_input_delta":
			update.Input = cliPrefix(e.Input, cliToolFieldLimit)
		default:
			return nil
		}
	}
	r.stream.OnTool(update)
	return nil
}

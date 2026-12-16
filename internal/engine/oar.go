package engine

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/recally-io/dex/internal/runner/outbound"
)

func oarError(message, detail string, b AcpBinding) string {
	for _, server := range b.MCPServers {
		for _, v := range server.Env {
			if v.Value != "" {
				detail = strings.ReplaceAll(detail, v.Value, "[redacted]")
			}
		}
	}
	if len(detail) > acpErrorDetailLimit {
		detail = detail[len(detail)-acpErrorDetailLimit:]
	}
	if s := acpSanitizeError(detail); s != "" {
		return message + ": " + s
	}
	return message
}

func (c oarCapabilities) servers(servers []AcpMCPServer) []map[string]any {
	if c.refuses("mcpServers") || c.refuses("mcpServerCredentials") {
		return nil
	}
	var out []map[string]any
	for _, s := range servers {
		env := map[string]string{}
		for _, v := range s.Env {
			env[v.Name] = v.Value
		}
		switch {
		case slices.Contains(c.Transports, "stdio"):
			out = append(out, map[string]any{"name": s.Name, "command": s.Command, "args": s.Args, "env": env})
		case slices.Contains(c.Transports, "http") && env["DEX_MCP_URL"] != "" && env["DEX_MCP_TOKEN"] != "":
			out = append(out, map[string]any{"name": s.Name, "type": "http", "url": env["DEX_MCP_URL"], "headers": map[string]string{"Authorization": "Bearer " + env["DEX_MCP_TOKEN"]}})
		}
	}
	return out
}

func (a *Bots) oarArgs(ctx context.Context, b AcpBinding, p AcpPrompt, c oarCapabilities, dir string) (args []string, hash string, err error) {
	write := func(name string, data []byte) error {
		if b.remote == nil {
			return os.WriteFile(name, data, 0600)
		}
		return b.remote.client.Call(ctx, outbound.MethodWrite, &outbound.WriteParams{Path: name, Data: data, Private: true}, nil)
	}
	args = []string{"run", "--json"}
	if b.ModelID != "" {
		args = append(args, "--model", b.ModelID)
	}
	effort := b.ThinkingLevel
	if effort == "off" {
		model := a.Catalog.Models.GetModel(b.ProviderID, b.ModelID)
		if model == nil || model.ThinkingLevelMap[ai.ThinkingOff] == nil {
			effort = ""
		}
	}
	if effort != "" {
		args = append(args, "--effort", effort)
	}
	if b.ExternalID != "" {
		args = append(args, "--resume", b.ExternalID)
	} else if p.Handoff != nil {
		p.Text = p.Handoff()
	}
	servers := c.servers(b.MCPServers)
	if len(servers) > 0 {
		data, err := json.Marshal(servers)
		if err != nil {
			return nil, "", err
		}
		file := path.Join(dir, "mcp.json")
		if err := write(file, data); err != nil {
			return nil, "", err
		}
		args = append(args, "--mcp-config", file)
	}
	instructions := b.cliInstructions(len(servers) > 0)
	if c.refuses("appendSystemPrompt") {
		if p.UserMessage && !strings.HasPrefix(strings.TrimSpace(p.InputText), "/") {
			prefix, h := acpInstructionPrefix(instructions, b.InstructionsHash)
			p.Text, hash = prefix+p.Text, h
		}
	} else if instructions != "" {
		file := path.Join(dir, "instructions.txt")
		if err := write(file, []byte(instructions)); err != nil {
			return nil, "", err
		}
		args = append(args, "--append-system-prompt-file", file)
		hash = acpInstructionsHash(instructions)
	}
	blocks := a.acpPromptContent(p, c.Images)
	for i, block := range blocks {
		switch v := block.(type) {
		case acpTextContent:
			p.Text = v.Text
		case acpImageContent:
			file := path.Join(dir, fmt.Sprintf("image-%d.%s", i, strings.TrimPrefix(v.MimeType, "image/")))
			if err := write(file, v.Data); err != nil {
				return nil, "", err
			}
			if i == 1 {
				args = append(args, "--image")
			}
			args = append(args, file)
		}
	}
	return append(args, "--", b.Args, p.Text), hash, nil
}

func (a *Bots) promptOAR(ctx context.Context, l acpLauncher, b AcpBinding, p AcpPrompt, stream AcpStream, h AcpTurnHooks) (answer, failure string) {
	if b.Mode != "" && b.Mode != "full-access" {
		return "", "OAR requires Full access mode."
	}
	caps, err := a.Catalog.oarCapabilities(ctx, l, b)
	if err != nil {
		return "", err.Error()
	}
	if b.Workdir.RunnerID != "" && len(caps.servers(b.MCPServers)) == 0 {
		return "", fmt.Sprintf("This model needs the Dex MCP bridge to work on Runner %s.", b.Workdir.RunnerID)
	}
	dir, cleanup, err := cliTempDir(ctx, b.remote, "dex-oar-")
	if err != nil {
		return "", "Could not create the OAR temporary directory."
	}
	defer cleanup()
	args, hash, err := a.oarArgs(ctx, b, p, caps, dir)
	if err != nil {
		return "", "Could not prepare OAR input files."
	}
	b.Argv = args
	fresh := b.ExternalID == ""
	if fresh {
		if err := h.ClaimCreation(ctx); err != nil {
			return "", "Could not reserve the OAR session."
		}
	}
	run := oarRun{stream: stream, hooks: h, inputs: map[string]string{}}
	// Roll back only before the CLI reports a session. A lost connection does
	// not prove that the process exited or that the prompt was rejected.
	rollback := true
	defer func() {
		if !rollback || run.rootSession != "" {
			return
		}
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := h.SetInput(clean, p.SeenInput); err != nil {
			failure += " Could not restore the OAR input record."
		}
		if fresh && (h.ReleaseCreation == nil || h.ReleaseCreation(clean) != nil) {
			failure += " Could not release the OAR session."
		}
	}()
	if err := h.SetInput(ctx, p.InputID); err != nil {
		return "", "Could not save the OAR input record."
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	limit := cmp.Or(a.config.AcpTimeout, acpDefaultTimeout)
	idle := time.AfterFunc(limit, func() { cancel(errAcpIdleLimit) })
	defer idle.Stop()
	proc, err := l.start(ctx, b)
	if err != nil {
		if errors.Is(err, syscall.E2BIG) {
			return "", "The OAR prompt exceeds the system argument size limit."
		}
		if b.remote != nil {
			rollback = !errors.Is(err, outbound.ErrUnknown)
			return "", remoteAcpStartFailure(err)
		}
		return "", "Could not start OAR."
	}
	rollback = false
	if err := h.SetGroup(ctx, b.ProcessGroup, proc.pgid); err != nil {
		rollback = proc.stop(false)
		return "", "Could not save the OAR process record. Check the project before retrying."
	}
	if h.Revoke != nil {
		defer h.Revoke()
	}
	reader := bufio.NewReader(proc.stdout)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			idle.Reset(limit)
			if err := run.record(ctx, line, fresh, hash); err != nil {
				failure = err.Error()
				break
			}
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				failure = AcpUnknownOutcome
			}
			break
		}
	}
	idle.Stop()
	gone := proc.stop(failure == "")
	if gone {
		clean, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		rollback = h.SetGroup(clean, proc.pgid, 0) == nil
	}
	if errors.Is(context.Cause(ctx), errAcpIdleLimit) {
		return "", acpIdleLimitMessage
	}
	if ctx.Err() != nil {
		return "", AcpUnknownOutcome
	}
	if failure != "" {
		return "", failure
	}
	if !gone {
		return "", AcpPreviousProcess
	}
	if proc.exitCode() != 0 || run.rootSession == "" || !run.finished || run.failed != "" {
		return "", oarError("OAR run failed", cmp.Or(run.failed, proc.stderr(), "Missing or invalid OAR outcome."), b)
	}
	return run.answer.String(), ""
}

type oarOutcome struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
}

type oarRun struct {
	stream      AcpStream
	hooks       AcpTurnHooks
	rootSession string
	finished    bool
	failed      string
	answer      strings.Builder
	inputs      map[string]string
}

func (r *oarRun) record(ctx context.Context, line []byte, fresh bool, hash string) error {
	var row struct {
		Kind    string   `json:"kind"`
		Session string   `json:"sessionId"`
		Path    []string `json:"agentPath"`
		Body    struct {
			Events []jsontext.Value `json:"events"`
		} `json:"body"`
		Outcome     oarOutcome `json:"outcome"`
		Disposition oarOutcome `json:"disposition"`
	}
	if json.Unmarshal(line, &row) != nil {
		return errors.New("invalid OAR record")
	}
	if row.Kind == "" {
		r.finished = row.Outcome.Kind == "completed" || row.Disposition.Kind == "handled"
		if !r.finished {
			r.failed = cmp.Or(row.Outcome.Reason, row.Outcome.Kind, "Invalid OAR outcome.")
		}
		return nil
	}
	if len(row.Path) > 0 || row.Session == "" {
		return nil
	}
	if r.rootSession == "" {
		r.rootSession = row.Session
		if fresh {
			if err := r.hooks.ConfirmCreation(ctx, row.Session); err != nil {
				return errors.New("could not save the OAR session. Check the project before retrying")
			}
		}
		if hash != "" && r.hooks.OnInstructions != nil {
			r.hooks.OnInstructions(hash)
		}
	}
	if row.Kind != "frame" || row.Session != r.rootSession {
		return nil
	}
	for _, raw := range row.Body.Events {
		var event struct {
			Kind string `json:"kind"`
		}
		if json.Unmarshal(raw, &event) != nil {
			return errors.New("invalid OAR event")
		}
		if err := r.event(event.Kind, raw); err != nil {
			return errors.New("invalid OAR " + event.Kind + " event")
		}
	}
	return nil
}

func (r *oarRun) event(kind string, raw jsontext.Value) error {
	switch kind {
	case "text_delta":
		var e struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		delta := acpPrefix(e.Text, acpTextLimit-r.answer.Len())
		r.answer.WriteString(delta)
		if r.stream.OnText != nil && delta != "" {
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
		if c := e.Usage.Context; c.Window > 0 && c.Tokens != nil && r.hooks.OnMetadata != nil {
			r.hooks.OnMetadata(AcpMetadata{Usage: &ACPUsage{Used: *c.Tokens, Size: c.Window}})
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
		Content []acpTextContent `json:"content"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		return err
	}
	update := AcpToolUpdate{ID: e.ID}
	switch kind {
	case "tool_call_started":
		update.Status, update.Name = "in_progress", e.Tool
		if e.Server == "dex" && e.Name != "" {
			update.Name = acpDexToolPrefix + e.Name
		}
	case "tool_call_input_delta":
		e.Input = acpPrefix(r.inputs[e.ID]+e.Delta, acpToolFieldLimit)
		r.inputs[e.ID] = e.Input
	case "tool_call_input":
		delete(r.inputs, e.ID)
	case "tool_call_ended":
		delete(r.inputs, e.ID)
		update.Status = "completed"
		if e.Result == "failed" {
			update.Status = "failed"
		}
		var output acpToolOutput
		for _, part := range e.Content {
			if part.Type == "text" {
				output.append(part.Text, true)
			}
		}
		if len(e.Content) > 0 {
			update.Output = new(output.display())
		}
	}
	if e.Input != "" {
		var args map[string]any
		switch {
		case len(e.Input) <= acpToolFieldLimit && json.Unmarshal([]byte(e.Input), &args) == nil:
			update.Input = args
		case kind != "tool_call_input_delta":
			update.Input = acpPrefix(e.Input, acpToolFieldLimit)
		default:
			return nil
		}
	}
	r.stream.OnTool(update)
	return nil
}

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
	"github.com/recally-io/dex/internal/cliproc"
	"github.com/recally-io/dex/internal/runner/outbound"
)

func oarError(message, detail string, b CLIBinding) string {
	for _, server := range b.MCPServers {
		for _, v := range server.Env {
			if v != "" {
				detail = strings.ReplaceAll(detail, v, "[redacted]")
			}
		}
	}
	if len(detail) > cliErrorDetailLimit {
		detail = detail[len(detail)-cliErrorDetailLimit:]
	}
	if s := cliSanitizeError(detail); s != "" {
		return message + ": " + s
	}
	return message
}

func (c oarCapabilities) servers(servers []CLIMCPServer) []map[string]any {
	if c.refuses("mcpServers") || c.refuses("mcpServerCredentials") {
		return nil
	}
	var out []map[string]any
	for _, s := range servers {
		env := s.Env
		switch {
		case slices.Contains(c.Transports, "stdio"):
			out = append(out, map[string]any{"name": s.Name, "command": s.Command, "args": s.Args, "env": env})
		case slices.Contains(c.Transports, "http") && env["DEX_MCP_URL"] != "" && env["DEX_MCP_TOKEN"] != "":
			out = append(out, map[string]any{"name": s.Name, "type": "http", "url": env["DEX_MCP_URL"], "headers": map[string]string{"Authorization": "Bearer " + env["DEX_MCP_TOKEN"]}})
		}
	}
	return out
}

func (a *Bots) oarArgs(ctx context.Context, b CLIBinding, p CLIPrompt, c oarCapabilities, dir string) (args []string, hash string, err error) {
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
			prefix, h := cliInstructionPrefix(instructions, b.InstructionsHash)
			p.Text, hash = prefix+p.Text, h
		}
	} else if instructions != "" {
		file := path.Join(dir, "instructions.txt")
		if err := write(file, []byte(instructions)); err != nil {
			return nil, "", err
		}
		args = append(args, "--append-system-prompt-file", file)
		hash = cliInstructionsHash(instructions)
	}
	blocks := a.cliPromptContent(p, c.Images)
	for i, block := range blocks {
		switch v := block.(type) {
		case cliTextContent:
			p.Text = v.Text
		case cliImageContent:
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

func (a *Bots) promptOAR(ctx context.Context, l cliLauncher, b CLIBinding, p CLIPrompt, stream CLIStream, h CLITurnHooks) (answer, failure string) {
	caps, err := a.Catalog.oarCapabilities(ctx, l, b)
	if err != nil {
		return "", err.Error()
	}
	if b.Workdir.RunnerID != "" && len(caps.servers(b.MCPServers)) == 0 {
		return "", fmt.Sprintf("This model needs the Dex MCP bridge to work on Runner %s.", b.Workdir.RunnerID)
	}
	if b.ExternalID != "" {
		if caps.canResume(b.ExternalID) {
			answer, failure = a.runOAR(ctx, l, b, p, stream, h, caps)
			if failure != oarResumeRefused {
				return answer, failure
			}
		}
		if err := h.ReplaceSession(ctx, b.ExternalID); err != nil {
			return "", "Could not reset the OAR session."
		}
		b.ExternalID, b.InstructionsHash, b.ProcessGroup = "", "", 0
	}
	return a.runOAR(ctx, l, b, p, stream, h, caps)
}

// OAR rejects blank, flag-like and NUL-containing session IDs.
func (c oarCapabilities) canResume(id string) bool {
	return !c.refuses("resume") && strings.TrimSpace(id) != "" && !strings.HasPrefix(id, "-") && !strings.ContainsRune(id, 0)
}

const oarResumeRefused = "OAR refused to open the saved session."

func (a *Bots) runOAR(ctx context.Context, l cliLauncher, b CLIBinding, p CLIPrompt, stream CLIStream, h CLITurnHooks, caps oarCapabilities) (answer, failure string) {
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
		if failure == "" || failure == oarResumeRefused {
			return
		}
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		// Invalidate a possibly modified remote session, even on cancellation.
		id := b.ExternalID
		if fresh {
			id = run.rootSession
		}
		if id != "" {
			if err := h.ReplaceSession(clean, id); err != nil {
				failure += " Could not reset the OAR session."
			}
			return
		}
		if !rollback {
			return
		}
		if fresh && (h.ReleaseCreation == nil || h.ReleaseCreation(clean) != nil) {
			failure += " Could not release the OAR session."
		}
	}()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	limit := cmp.Or(a.config.CLITimeout, cliDefaultTimeout)
	idle := time.AfterFunc(limit, func() { cancel(errCLIIdleLimit) })
	defer idle.Stop()
	proc, err := l.start(ctx, b)
	if err != nil {
		if errors.Is(err, syscall.E2BIG) {
			return "", "The OAR prompt exceeds the system argument size limit."
		}
		if b.remote != nil {
			rollback = !errors.Is(err, outbound.ErrUnknown)
			return "", remoteCLIStartFailure(err)
		}
		return "", "Could not start OAR."
	}
	rollback = false
	if err := h.SetGroup(ctx, b.ProcessGroup, proc.pgid); err != nil {
		rollback = proc.stop(false)
		return "", "Could not save the OAR process record. Check the project before retrying."
	}

	output := false
	reader := bufio.NewReader(proc.stdout)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			output = true
			idle.Reset(limit)
			if err := run.record(ctx, line, fresh, hash); err != nil {
				failure = err.Error()
				break
			}
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				failure = CLIUnknownOutcome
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
	if errors.Is(context.Cause(ctx), errCLIIdleLimit) {
		return "", cliIdleLimitMessage
	}
	if ctx.Err() != nil {
		return "", CLIUnknownOutcome
	}
	if failure != "" {
		return "", failure
	}
	if !gone {
		return "", CLIPreviousProcess
	}
	// OAR emits this diagnostic before runOpenedSession submits the prompt.
	// Never replay on a generic exit, a dropped stream or any protocol output.
	if !fresh && !output && rollback && proc.exitCode() == 1 && refusedOAROpen(b.Args, proc.stderr()) {
		return "", oarResumeRefused
	}
	if proc.exitCode() != 0 || run.rootSession == "" || !run.finished || run.failed != "" {
		return "", oarError("OAR run failed", cmp.Or(run.failed, proc.stderr(), "Missing or invalid OAR outcome."), b)
	}
	return run.answer.String(), ""
}

func refusedOAROpen(runtime, stderr string) bool {
	// A full stderr buffer can be a truncated tail of an unrelated failure.
	if len(stderr) >= cliproc.StderrLimit {
		return false
	}
	detail, ok := strings.CutPrefix(strings.TrimSuffix(stderr, "\n"), runtime+" session did not open: ")
	return ok && detail != "" && !strings.ContainsAny(detail, "\r\n")
}

type oarOutcome struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
}

type oarRun struct {
	stream      CLIStream
	hooks       CLITurnHooks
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
		delta := cliPrefix(e.Text, cliTextLimit-r.answer.Len())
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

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

func (c oarCapabilities) server(b *cliBridge) map[string]any {
	if b == nil || c.refuses("mcpServers") || c.refuses("mcpServerCredentials") {
		return nil
	}
	if slices.Contains(c.Transports, "stdio") {
		return map[string]any{"name": "dex", "command": b.command, "args": []string{cliproc.CLIMCPBridge},
			"env": map[string]string{"DEX_MCP_URL": b.url, "DEX_MCP_TOKEN": b.token}}
	}
	if slices.Contains(c.Transports, "http") {
		return map[string]any{"name": "dex", "type": "http", "url": b.url, "headers": map[string]string{"Authorization": "Bearer " + b.token}}
	}
	return nil
}

func (a *Bots) oarArgs(ctx context.Context, b CLIBinding, p CLIPrompt, c oarCapabilities, server map[string]any, dir string) (args []string, hash string, err error) {
	write := func(name string, data []byte) error {
		if b.remote == nil {
			return os.WriteFile(name, data, 0600)
		}
		return b.remote.Call(ctx, outbound.MethodWrite, &outbound.WriteParams{Path: name, Data: data, Private: true}, nil)
	}
	args = []string{"run", "--json"}
	target := p.Request.Target
	if target.Model.ModelID != "" {
		args = append(args, "--model", target.Model.ModelID)
	}
	effort := target.ThinkingLevel
	if effort == "off" {
		model := a.Catalog.Models.GetModel(target.Model.Provider, target.Model.ModelID)
		if model == nil || model.ThinkingLevelMap[ai.ThinkingOff] == nil {
			effort = ""
		}
	}
	if effort != "" {
		args = append(args, "--effort", effort)
	}
	history := p.History
	if b.ExternalID != "" {
		args = append(args, "--resume", b.ExternalID)
		history = p.Missed
	}
	if server != nil {
		data, err := json.Marshal([]map[string]any{server})
		if err != nil {
			return nil, "", err
		}
		file := path.Join(dir, "mcp.json")
		if err := write(file, data); err != nil {
			return nil, "", err
		}
		args = append(args, "--mcp-config", file)
	}
	text := history.Prompt(p.Request)
	instructions := b.cliInstructions(target.Instructions, server != nil)
	// The instructions always include either bridge routing or the no-tools note.
	next := cliInstructionsHash(instructions)
	if !c.refuses("appendSystemPrompt") {
		file := path.Join(dir, "instructions.txt")
		if err := write(file, []byte(instructions)); err != nil {
			return nil, "", err
		}
		args = append(args, "--append-system-prompt-file", file)
		if next != b.InstructionsHash {
			hash = next
		}
	} else if next != b.InstructionsHash && p.Request.EntryKind == "dex.user" && !strings.HasPrefix(strings.TrimSpace(p.Request.Text), "/") {
		header := "[Bot Instructions]"
		if b.InstructionsHash != "" {
			header = "[Updated Bot Instructions]"
		}
		text = header + "\n" + instructions + "\n\n[User Message]\n" + text
		hash = next
	}
	text, images := a.cliPromptContent(text, p.Request, c.Images)
	if len(images) > 0 {
		args = append(args, "--image")
	}
	for i, image := range images {
		file := path.Join(dir, fmt.Sprintf("image-%d.%s", i+1, strings.TrimPrefix(image.MimeType, "image/")))
		if err := write(file, image.Data); err != nil {
			return nil, "", err
		}
		args = append(args, file)
	}
	return append(args, "--", b.Runtime, text), hash, nil
}

const (
	// CLIDisconnectedUnknown marks a disconnect without a safe continuation. Keep the stored value for existing receipts.
	CLIDisconnectedUnknown = "cli:runner-dropped-after-turn"
	CLIRunnerDropped       = "The Runner disconnected before the CLI turn finished."
	CLIResumeUnavailable   = "The interrupted CLI session could not be resumed."
)

func (a *Bots) promptOAR(ctx context.Context, b CLIBinding, p CLIPrompt, stream CLIStream, h CLITurnHooks) (answer, failure string) {
	caps, err := a.Catalog.oarCapabilities(ctx, b, p.Request.Target.Model.Provider)
	if err != nil {
		return "", err.Error()
	}
	if p.RequireResume && !caps.canResume(b.ExternalID) {
		return "", CLIResumeUnavailable
	}
	server := caps.server(b.bridge)
	if b.project.Remote && server == nil {
		return "", fmt.Sprintf("This model needs the Dex MCP bridge to work on Runner %s.", b.project.RunnerID)
	}
	if b.ExternalID != "" {
		if caps.canResume(b.ExternalID) {
			answer, failure = a.runOAR(ctx, b, p, stream, h, caps, server)
			if failure != oarResumeRefused {
				return answer, failure
			}
			if p.RequireResume {
				return "", CLIResumeUnavailable
			}
			b.ProcessGroup = 0
		}
		if err := h.ReplaceSession(ctx, b.ExternalID); err != nil {
			return "", "Could not reset the OAR session."
		}
		b.ExternalID, b.InstructionsHash = "", ""
	}
	return a.runOAR(ctx, b, p, stream, h, caps, server)
}

// OAR rejects blank, flag-like and NUL-containing session IDs.
func (c oarCapabilities) canResume(id string) bool {
	return !c.refuses("resume") && strings.TrimSpace(id) != "" && !strings.HasPrefix(id, "-") && !strings.ContainsRune(id, 0)
}

const oarResumeRefused = "OAR refused to open the saved session."

func (a *Bots) runOAR(ctx context.Context, b CLIBinding, p CLIPrompt, stream CLIStream, h CLITurnHooks, caps oarCapabilities, server map[string]any) (answer, failure string) {
	dir, cleanup, err := cliTempDir(ctx, b.remote, "dex-oar-")
	if err != nil {
		return "", "Could not create the OAR temporary directory."
	}
	defer cleanup()
	args, hash, err := a.oarArgs(ctx, b, p, caps, server, dir)
	if err != nil {
		return "", "Could not prepare OAR input files."
	}
	fresh := b.ExternalID == ""
	run := oarRun{expectedSession: b.ExternalID, stream: stream, hooks: h, inputs: map[string]string{}}
	defer func() {
		if failure == "" || failure == oarResumeRefused || (failure == CLIRunnerDropped && p.ResumeAfterDrop) {
			return
		}
		// Invalidate a possibly modified session, even on cancellation.
		if id := cmp.Or(b.ExternalID, run.rootSession); id != "" {
			clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			if err := h.ReplaceSession(clean, id); err != nil {
				failure += " Could not reset the OAR session."
			}
		}
	}()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	limit := cmp.Or(a.config.CLITimeout, cliDefaultTimeout)
	idle := time.AfterFunc(limit, func() { cancel(errCLIIdleLimit) })
	defer idle.Stop()
	proc, err := b.start(ctx, args)
	if err != nil {
		if errors.Is(err, syscall.E2BIG) {
			return "", "The OAR prompt exceeds the system argument size limit."
		}
		if b.remote != nil {
			return "", remoteCLIStartFailure(err)
		}
		return "", "Could not start OAR."
	}
	if err := h.SetGroup(ctx, b.ProcessGroup, proc.pgid); err != nil {
		proc.stop(false)
		return "", "Could not save the OAR process record. Check the project before retrying."
	}

	output := false
	reader := bufio.NewReader(proc.stdout)
	for {
		line, readErr := reader.ReadBytes('\n')
		// A broken Runner stream can end in the middle of a JSON record.
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			failure = CLIUnknownOutcome
			if errors.Is(readErr, outbound.ErrUnknown) && ctx.Err() == nil {
				switch {
				case run.failed != "":
					failure = oarError("OAR run failed", run.failed, b)
				case !run.confirmed || run.finished || run.turnEnded:
					failure = CLIDisconnectedUnknown
				default:
					failure = CLIRunnerDropped
				}
			}
			break
		}
		if len(bytes.TrimSpace(line)) > 0 {
			output = true
			idle.Reset(limit)
			if err := run.record(ctx, line, fresh, hash); err != nil {
				failure = err.Error()
				break
			}
		}
		if readErr != nil {
			break
		}
	}
	idle.Stop()
	result := proc.stop(failure == "")
	cleared := false
	if result.GroupGone {
		clean, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		cleared = h.SetGroup(clean, proc.pgid, 0) == nil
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
	if !result.GroupGone {
		return "", CLIPreviousProcess
	}
	// OAR emits this diagnostic before runOpenedSession submits the prompt.
	// Never replay on a generic exit, a dropped stream or any protocol output.
	if !fresh && !output && cleared && result.ExitCode == 1 && refusedOAROpen(b.Runtime, result.Stderr) {
		return "", oarResumeRefused
	}
	if result.ExitCode != 0 || run.rootSession == "" || !run.finished || run.failed != "" {
		return "", oarError("OAR run failed", cmp.Or(run.failed, result.Stderr, "Missing or invalid OAR outcome."), b)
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
	stream            CLIStream
	hooks             CLITurnHooks
	expectedSession   string
	promptID, inputID string
	confirmed         bool
	rootSession       string
	turnEnded         bool // The root turn can end before OAR sends its final summary.
	finished          bool
	failed            string
	answer            strings.Builder
	inputs            map[string]string
}

func (r *oarRun) record(ctx context.Context, line []byte, fresh bool, hash string) error {
	var row struct {
		ID        string   `json:"id"`
		RequestID string   `json:"requestId"`
		Direction string   `json:"direction"`
		Kind      string   `json:"kind"`
		Session   string   `json:"sessionId"`
		Path      []string `json:"agentPath"`
		Body      struct {
			Kind       string           `json:"kind"`
			InputID    string           `json:"inputId"`
			Queued     string           `json:"queued"`
			ResponseTo string           `json:"responseTo"`
			Native     jsontext.Value   `json:"native"`
			Events     []jsontext.Value `json:"events"`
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
	if len(row.Path) > 0 || row.Session == "" || (r.expectedSession != "" && r.expectedSession != row.Session) {
		return nil
	}
	if r.rootSession == "" {
		if fresh {
			if err := r.hooks.SetExternalID(ctx, row.Session); err != nil {
				return errors.New("could not save the OAR session. Check the project before retrying")
			}
		}
		r.rootSession = row.Session
		if hash != "" && r.hooks.OnInstructions != nil {
			r.hooks.OnInstructions(hash)
		}
	}
	if row.Session != r.rootSession {
		return nil
	}
	if row.Kind == "request" && row.Direction == "toRuntime" && row.Body.Kind == "prompt" {
		r.promptID, r.inputID = row.ID, row.Body.InputID
		r.confirmed, r.turnEnded = false, false
	}
	if row.Kind == "response" && r.promptID != "" && row.RequestID == r.promptID {
		if row.Body.Kind != "accepted" || row.Body.Queued != "" {
			r.confirmed = false
		} else if len(row.Body.Native) > 0 {
			// Codex and Cursor return the native turn or run ID. Other adapters
			// can accept a prompt as soon as they write it to the child.
			var reply struct {
				RunID string `json:"runId"`
				Turn  struct {
					ID string `json:"id"`
				} `json:"turn"`
			}
			if json.Unmarshal(row.Body.Native, &reply) == nil && (reply.Turn.ID != "" || reply.RunID != "") {
				r.confirmed = true
			}
		}
	}
	if row.Kind != "frame" {
		return nil
	}
	for _, raw := range row.Body.Events {
		var event struct {
			Kind      string   `json:"kind"`
			InputID   string   `json:"inputId"`
			RequestID string   `json:"requestId"`
			InputIDs  []string `json:"inputIds"`
		}
		if json.Unmarshal(raw, &event) != nil {
			return errors.New("invalid OAR event")
		}
		matched := event.InputID != "" && event.InputID == r.inputID
		named := event.InputID != ""
		if event.InputIDs != nil {
			named, matched = true, slices.Contains(event.InputIDs, r.inputID)
		}
		foreign := row.Body.ResponseTo != "" && row.Body.ResponseTo != r.promptID || named && !matched
		if foreign && event.Kind == "turn_ended" {
			continue
		}
		if r.promptID != "" && !foreign {
			switch event.Kind {
			case "turn_active", "user_message", "turn_ended":
				if matched || row.Body.ResponseTo == r.promptID {
					r.confirmed = true
				}
			case "text_delta", "reasoning", "tool_call_started":
				if row.Body.ResponseTo == r.promptID {
					r.confirmed = true
				}
			case "input_queued", "input_dropped", "input_handled":
				if matched || event.RequestID == r.promptID {
					r.confirmed = false
				}
			}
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
		r.turnEnded = true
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

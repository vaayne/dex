package antigravity

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/vaayne/dex/oar/cli"
	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/internal/jsonx"
	oruntime "github.com/vaayne/dex/oar/runtime"
)

const maxInputBytes = 185000

type runResult struct {
	openErr  string
	outcome  contract.TurnOutcome
	exitCode int
	stderr   string
}

type antigravityRun struct {
	client *acpClient
	reader *io.PipeReader
	writer *io.PipeWriter
	ctx    context.Context
	done   chan struct{}
	mu     sync.Mutex
	result runResult
}

func (r *antigravityRun) setResult(result runResult) {
	r.mu.Lock()
	r.result = result
	r.mu.Unlock()
}

func (r *antigravityRun) stop(graceful bool) cli.Result {
	if !graceful || r.ctx.Err() != nil {
		_ = r.reader.Close()
		r.client.kill()
	}
	select {
	case <-r.done:
	case <-time.After(3 * time.Second):
		r.client.kill()
		select {
		case <-r.done:
		case <-time.After(2 * time.Second):
		}
	}
	_ = r.reader.Close()
	r.mu.Lock()
	result := r.result
	r.mu.Unlock()
	pgid := r.client.pid()
	stderr := result.stderr
	exitCode := result.exitCode
	if result.openErr != "" {
		stderr = "antigravity session did not open: " + trimErrorDetail(result.openErr)
		exitCode = 1
	}
	return cli.Result{
		GroupGone: pgid > 0 && cli.WaitGroupExit(pgid),
		ExitCode:  exitCode,
		Stderr:    stderr,
	}
}

// StartRun starts one Antigravity run with parsed arguments.
func StartRun(ctx context.Context, spec cli.Spec, runSpec cli.RunSpec) (*cli.Process, error) {
	if runSpec.Runtime != RuntimeID {
		return nil, fmt.Errorf("oar: runtime %q is not supported; only antigravity is supported", runSpec.Runtime)
	}
	install := detectInstallation(ctx, spec.Env)
	if install.Kind != "available" {
		reason := install.Reason
		if reason == "" {
			reason = "executable not found"
		}
		return nil, fmt.Errorf("oar: antigravity executable unavailable: %s: %w", reason, oruntime.ErrNotFound)
	}
	reader, writer := io.Pipe()
	client, err := startACP(ctx, install.Command, spec.CWD, spec.Env, writer, install.Version)
	if err != nil {
		_ = writer.Close()
		_ = reader.Close()
		return nil, err
	}
	run := &antigravityRun{client: client, reader: reader, writer: writer, ctx: ctx, done: make(chan struct{})}
	go func() {
		result := executeRun(ctx, client, writer, spec, runSpec, install)
		run.setResult(result)
		_ = writer.Close()
		close(run.done)
	}()
	return cli.NewProcess(reader, client.pid(), run.stop), nil
}

func executeRun(ctx context.Context, client *acpClient, out io.Writer, spec cli.Spec, runSpec cli.RunSpec, install Installation) runResult {
	initialized, err := initializeACP(ctx, client)
	if err != nil {
		client.closeProcess(false)
		return runResult{openErr: err.Error(), exitCode: 1}
	}
	opened, sessionID, err := openRunSession(ctx, client, spec, runSpec, initialized)
	if err != nil {
		client.closeProcess(false)
		return runResult{openErr: err.Error(), exitCode: 1}
	}
	if err := configureSessionModel(ctx, client, sessionID, opened, runSpec.Model, runSpec.Effort, defaultCommandTimeout); err != nil {
		client.closeProcess(false)
		return runResult{openErr: err.Error(), exitCode: 1}
	}
	client.flushSession(install.Version)
	outcome := runPrompt(ctx, client, sessionID, runSpec, opened)
	writeOutcomeLine(out, outcome)
	initializedCaps := jsonx.Map(jsonx.Map(initialized["agentCapabilities"])["sessionCapabilities"])
	if ctx.Err() == nil && hasCapability(initializedCaps["close"]) {
		closeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, _ = client.request(closeCtx, "session/close", map[string]any{"sessionId": sessionID})
		cancel()
	}
	client.closeProcess(ctx.Err() == nil)
	exitCode := 0
	if outcome.Kind != "completed" {
		exitCode = 1
	}
	return runResult{outcome: outcome, exitCode: exitCode, stderr: ""}
}

func openRunSession(ctx context.Context, client *acpClient, spec cli.Spec, runSpec cli.RunSpec, initialized map[string]any) (map[string]any, string, error) {
	servers, err := loadMCPServers(runSpec.MCPConfigPath, initialized)
	if err != nil {
		return nil, "", err
	}
	meta, err := sessionMeta(runSpec, initialized)
	if err != nil {
		return nil, "", err
	}
	params := map[string]any{"cwd": spec.CWD, "mcpServers": servers}
	if meta != nil {
		params["_meta"] = meta
	}
	if runSpec.Resume == "" {
		openCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		raw, err := client.request(openCtx, "session/new", params)
		cancel()
		if err != nil {
			return nil, "", err
		}
		response := jsonx.DecodeParams(raw)
		sessionID := strings.TrimSpace(jsonx.String(response["sessionId"]))
		if sessionID == "" {
			return nil, "", errors.New("ACP session/new returned no session id")
		}
		client.setSessionID(sessionID)
		client.emitValueFrame("session/new", response, handshakeEvents(response))
		return response, sessionID, nil
	}
	sessionCaps := jsonx.Map(jsonx.Map(initialized["agentCapabilities"])["sessionCapabilities"])
	if err := verifyResumeCwd(ctx, client, initialized, runSpec.Resume, spec.CWD, defaultCommandTimeout); err != nil {
		return nil, "", err
	}
	method := ""
	switch {
	case hasCapability(sessionCaps["resume"]):
		method = "session/resume"
	case func() bool {
		load, _ := jsonx.Map(initialized["agentCapabilities"])["loadSession"].(bool)
		return load
	}():
		method = "session/load"
	default:
		return nil, "", errors.New("ACP runtime does not support session resume")
	}
	client.setSessionID(runSpec.Resume)
	openCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	raw, err := client.request(openCtx, method, withSessionID(params, runSpec.Resume))
	cancel()
	if err != nil {
		return nil, "", err
	}
	response := jsonx.DecodeParams(raw)
	if response == nil {
		response = map[string]any{}
	}
	client.emitValueFrame(method, response, handshakeEvents(response))
	return response, runSpec.Resume, nil
}

func withSessionID(params map[string]any, sessionID string) map[string]any {
	out := maps.Clone(params)
	if out == nil {
		out = make(map[string]any, 1)
	}
	out["sessionId"] = sessionID
	return out
}

func sessionMeta(runSpec cli.RunSpec, initialized map[string]any) (map[string]any, error) {
	if runSpec.InstructionsFile == "" {
		return nil, nil
	}
	data, err := os.ReadFile(runSpec.InstructionsFile) //nolint:gosec // The owner supplies the instructions file path.
	if err != nil {
		return nil, fmt.Errorf("oar: read instructions: %w", err)
	}
	capabilities := jsonx.Map(initialized["agentCapabilities"])
	native := jsonx.Map(jsonx.Map(capabilities["_meta"])["antigravity"])
	appendCap := jsonx.Map(native["systemPrompt"])["append"]
	enabled, _ := appendCap.(bool)
	if !enabled {
		return nil, errors.New("unsupported session option appendSystemPrompt: antigravity does not advertise systemPrompt.append")
	}
	return map[string]any{
		"antigravity": map[string]any{"systemPrompt": map[string]any{"append": string(data)}},
	}, nil
}

var reservedMCPNames = map[string]bool{
	"__proto__": true, "__defineGetter__": true, "__defineSetter__": true,
	"__lookupGetter__": true, "__lookupSetter__": true,
}

func loadMCPServers(path string, initialized map[string]any) ([]map[string]any, error) {
	if path == "" {
		return []map[string]any{}, nil
	}
	data, err := os.ReadFile(path) //nolint:gosec // The owner supplies the MCP config file path.
	if err != nil {
		return nil, fmt.Errorf("oar: read mcp config: %w", err)
	}
	var parsed any
	if json.Unmarshal(data, &parsed) != nil {
		return nil, errors.New("--mcp-config: invalid JSON")
	}
	var entries []any
	if object, ok := parsed.(map[string]any); ok {
		entries, ok = object["mcpServers"].([]any)
		if !ok {
			return nil, errors.New("--mcp-config: expected an array of OAR stdio or HTTP servers, optionally under mcpServers")
		}
	} else if list, ok := parsed.([]any); ok {
		entries = list
	} else {
		return nil, errors.New("--mcp-config: expected an array of OAR stdio or HTTP servers, optionally under mcpServers")
	}
	out := make([]map[string]any, 0, len(entries))
	seen := map[string]bool{}
	hasHTTP := false
	for _, raw := range entries {
		entry, ok := raw.(map[string]any)
		if !ok {
			return nil, errors.New("--mcp-config: expected an array of OAR stdio or HTTP servers, optionally under mcpServers")
		}
		name, _ := entry["name"].(string)
		if name == "" {
			return nil, errors.New("mcpServers has an entry with an empty name")
		}
		if seen[name] {
			return nil, fmt.Errorf("mcpServers names %q twice; names are unique within a session", name)
		}
		if reservedMCPNames[name] {
			return nil, fmt.Errorf("unsupported session option mcpServers: mcpServers name %q is reserved: some runtimes drop a server so named without a word", name)
		}
		seen[name] = true
		transport, _ := entry["type"].(string)
		if transport == "http" {
			hasHTTP = true
			for key := range entry {
				switch key {
				case "name", "type", "url", "headers", "origin":
				default:
					return nil, errors.New("--mcp-config: unsupported field for the selected MCP transport")
				}
			}
			urlValue, _ := entry["url"].(string)
			if urlValue == "" {
				return nil, errors.New("--mcp-config: expected an array of OAR stdio or HTTP servers, optionally under mcpServers")
			}
			if origin, ok := entry["origin"]; ok && origin != nil {
				if text, _ := origin.(string); text != "serveMcpTools" {
					return nil, errors.New("--mcp-config: expected an array of OAR stdio or HTTP servers, optionally under mcpServers")
				}
			}
			headers, err := stringPairs(entry["headers"])
			if err != nil {
				return nil, err
			}
			if len(headers) > 0 {
				return nil, errors.New("unsupported session option mcpServerCredentials: antigravity stores session MCP headers in plain text; use the Dex token-file bridge")
			}
			out = append(out, map[string]any{
				"type": "http", "name": name, "url": urlValue, "headers": headers,
			})
			continue
		}
		if transport != "" {
			return nil, errors.New("--mcp-config: unsupported field for the selected MCP transport")
		}
		for key := range entry {
			switch key {
			case "name", "command", "args", "env":
			default:
				return nil, errors.New("--mcp-config: unsupported field for the selected MCP transport")
			}
		}
		command, _ := entry["command"].(string)
		if command == "" {
			return nil, errors.New("--mcp-config: expected an array of OAR stdio or HTTP servers, optionally under mcpServers")
		}
		args := make([]string, 0)
		if rawArgs, ok := entry["args"]; ok && rawArgs != nil {
			list, ok := rawArgs.([]any)
			if !ok {
				return nil, errors.New("--mcp-config: expected an array of OAR stdio or HTTP servers, optionally under mcpServers")
			}
			for _, rawArg := range list {
				value, ok := rawArg.(string)
				if !ok {
					return nil, errors.New("--mcp-config: expected an array of OAR stdio or HTTP servers, optionally under mcpServers")
				}
				args = append(args, value)
			}
		}
		env, err := stringPairs(entry["env"])
		if err != nil {
			return nil, err
		}
		if len(env) > 0 {
			return nil, errors.New("unsupported session option mcpServerCredentials: antigravity stores session MCP environment values in plain text; use the Dex token-file bridge")
		}
		out = append(out, map[string]any{
			"name": name, "command": command, "args": args, "env": env,
		})
	}
	if hasHTTP {
		capabilities := jsonx.Map(jsonx.Map(initialized["agentCapabilities"])["mcpCapabilities"])
		if capabilities["http"] != true {
			return nil, errors.New("unsupported session option mcpServers: the agent's initialize declares no mcpCapabilities.http, so it attaches no http MCP server")
		}
	}
	return out, nil
}

func stringPairs(value any) ([]map[string]string, error) {
	if value == nil {
		return []map[string]string{}, nil
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("--mcp-config: expected an array of OAR stdio or HTTP servers, optionally under mcpServers")
	}
	out := make([]map[string]string, 0, len(object))
	for key, raw := range object {
		text, ok := raw.(string)
		if !ok {
			return nil, errors.New("--mcp-config: expected an array of OAR stdio or HTTP servers, optionally under mcpServers")
		}
		out = append(out, map[string]string{"name": key, "value": text})
	}
	return out, nil
}

func buildPromptBlocks(runSpec cli.RunSpec) ([]map[string]any, error) {
	blocks := make([]map[string]any, 0, len(runSpec.Images)+1)
	for _, image := range runSpec.Images {
		data, err := os.ReadFile(image) //nolint:gosec // The owner supplies the image path.
		if err != nil {
			return nil, fmt.Errorf("cannot read image %s: %w", image, err)
		}
		mediaType := imageMediaType(image)
		if mediaType == "" {
			return nil, fmt.Errorf("not a png, jpeg, gif or webp image: %s", image)
		}
		absolute := image
		if resolved, err := filepath.Abs(image); err == nil {
			absolute = resolved
		}
		blocks = append(blocks, map[string]any{
			"type": "image", "mimeType": mediaType,
			"data": base64.StdEncoding.EncodeToString(data),
			"uri":  (&url.URL{Scheme: "file", Path: absolute}).String(),
		})
	}
	if runSpec.Prompt != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": runSpec.Prompt})
	}
	if len(blocks) == 0 {
		return nil, errors.New("prompt or images are required")
	}
	return blocks, nil
}

func imageMediaType(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	}
	return ""
}

func runPrompt(ctx context.Context, client *acpClient, sessionID string, runSpec cli.RunSpec, _ map[string]any) contract.TurnOutcome {
	if len(runSpec.Prompt) > maxInputBytes {
		outcome := contract.TurnOutcome{
			Kind: "failed", Failure: contract.FailureInputTooLarge,
			Reason: fmt.Sprintf("input is %d bytes, over OAR's %d-byte bound; split the prompt before sending", len(runSpec.Prompt), maxInputBytes),
		}
		client.emitValueFrame("session/prompt/error", map[string]any{"message": outcome.Reason}, []contract.EventBody{turnEnded(outcome)})
		return outcome
	}
	blocks, err := buildPromptBlocks(runSpec)
	if err != nil {
		outcome := contract.TurnOutcome{Kind: "failed", Failure: contract.FailureInvalidRequest, Reason: err.Error()}
		client.emitValueFrame("session/prompt/error", map[string]any{"message": err.Error()}, []contract.EventBody{turnEnded(outcome)})
		return outcome
	}
	client.beginPrompt()
	raw, err := client.request(ctx, "session/prompt", map[string]any{"sessionId": sessionID, "prompt": blocks})
	seen := client.endPrompt()
	if err != nil {
		if ctx.Err() != nil {
			_ = client.notify("session/cancel", map[string]any{"sessionId": sessionID})
		}
		outcome := promptErrorOutcome(err)
		native := map[string]any{"message": err.Error()}
		if rpc, ok := errors.AsType[*acpRPCError](err); ok {
			native["code"] = rpc.Code
			if len(rpc.Data) > 0 {
				native["data"] = rpc.Data
			}
		}
		client.emitValueFrame("session/prompt/error", native, []contract.EventBody{turnEnded(outcome)})
		return outcome
	}
	response := jsonx.DecodeParams(raw)
	if response == nil {
		response = map[string]any{}
	}
	outcome := antigravityPromptOutcome(response, seen, time.Now())
	events := make([]contract.EventBody, 0, 3)
	if usage := promptUsageEvent(response); usage != nil {
		events = append(events, contract.EventBody{Kind: "usage", Usage: usage})
	}
	events = append(events, turnEnded(outcome))
	client.emitValueFrame("session/prompt", response, events)
	return outcome
}

func turnEnded(outcome contract.TurnOutcome) contract.EventBody {
	raw, _ := json.Marshal(outcome)
	return contract.EventBody{Kind: "turn_ended", Outcome: raw}
}

func antigravityPromptOutcome(response map[string]any, seen []promptUpdate, receivedAt time.Time) contract.TurnOutcome {
	if notice := antigravityQuotaNotice(response, seen, receivedAt); notice != nil {
		return *notice
	}
	return PromptOutcome(asString(response["stopReason"]))
}

func promptErrorOutcome(err error) contract.TurnOutcome {
	if err == nil {
		return contract.TurnOutcome{Kind: "failed", Failure: contract.FailureUnknown, Reason: "prompt failed"}
	}
	if quota := antigravityQuotaError(err, time.Now()); quota != nil {
		return *quota
	}
	reason := err.Error()
	failure := contract.FailureUnknown
	if rpc, ok := errors.AsType[*acpRPCError](err); ok {
		reason = rpc.Message
		if len(rpc.Data) > 0 {
			var data string
			if json.Unmarshal(rpc.Data, &data) == nil && data != "" {
				reason += ": " + data
			}
		}
		if rpc.Code == -32000 {
			failure = contract.FailureAuth
		}
	}
	if strings.Contains(strings.ToLower(reason), "exited") {
		failure = contract.FailureRuntimeExited
	}
	return contract.TurnOutcome{Kind: "failed", Failure: failure, Reason: reason}
}

func promptUsageEvent(response map[string]any) *contract.UsageReport {
	usage := jsonx.Map(response["usage"])
	if usage == nil {
		return nil
	}
	total, hasTotal := asNumber(usage["totalTokens"])
	output, hasOutput := asNumber(usage["outputTokens"])
	inputReported, hasInput := asNumber(usage["inputTokens"])
	if !hasTotal || !hasOutput || !hasInput || output < 0 || inputReported < 0 || total-output < inputReported {
		return nil
	}
	input := total - output
	totals := &contract.TokenTotals{Input: int64(input), Output: int64(output)}
	if read, ok := asNumber(usage["cachedReadTokens"]); ok && read >= 0 && read <= input {
		value := int64(read)
		totals.CacheRead = &value
	}
	if write, ok := usage["cachedWriteTokens"].(float64); ok && write == 0 {
		value := int64(0)
		totals.CacheWrite = &value
	}
	if thought, ok := asNumber(usage["thoughtTokens"]); ok && thought >= 0 && thought <= output {
		value := int64(thought)
		totals.Reasoning = &value
	}
	return &contract.UsageReport{Tokens: totals}
}

func writeOutcomeLine(out io.Writer, outcome contract.TurnOutcome) {
	data, err := json.Marshal(map[string]any{"outcome": outcome})
	if err != nil {
		return
	}
	_, _ = out.Write(append(data, '\n'))
}

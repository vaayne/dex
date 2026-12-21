// Package fakeagy provides a test process that behaves like the Antigravity
// CLI and its native ACP server. Tests install a wrapper script pointing at
// the test binary.
package fakeagy

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Behavior configures the fake agy executable.
type Behavior struct {
	Version              string              `json:"version,omitempty"`
	LoggedOut            bool                `json:"loggedOut,omitempty"`
	RequestLogFile       string              `json:"requestLogFile,omitempty"`
	SessionID            string              `json:"sessionId,omitempty"`
	SavedCwd             string              `json:"savedCwd,omitempty"`
	ResumeError          *RPCError           `json:"resumeError,omitempty"`
	PromptError          *RPCError           `json:"promptError,omitempty"`
	PromptText           string              `json:"promptText,omitempty"`
	PromptDelayMs        int                 `json:"promptDelayMs,omitempty"`
	QuotaNotice          bool                `json:"quotaNotice,omitempty"`
	OmitConfigUpdate     string              `json:"omitConfigUpdate,omitempty"`
	NoSystemPromptAppend bool                `json:"noSystemPromptAppend,omitempty"`
	NoModelOption        bool                `json:"noModelOption,omitempty"`
	ModelEfforts         map[string][]string `json:"modelEfforts,omitempty"`
	Models               []string            `json:"models,omitempty"`
	Usage                map[string]any      `json:"usage,omitempty"`
	Credits              map[string]any      `json:"credits,omitempty"`
	LoginURL             string              `json:"loginUrl,omitempty"`
	LoginNoPrompt        bool                `json:"loginNoPrompt,omitempty"`
	LoginExitError       bool                `json:"loginExitError,omitempty"`
	VersionUnsupported   string              `json:"versionUnsupported,omitempty"`
	ModelsLoggedOutText  bool                `json:"modelsLoggedOutText,omitempty"`
	CloseFailure         bool                `json:"closeFailure,omitempty"`
	SessionListCursor    bool                `json:"sessionListCursor,omitempty"`
}

type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

// WriteWrapper writes an agy command that re-executes the current test binary
// and dispatches to Run before the test runner starts.
func WriteWrapper(dir, stateDir string) (string, error) {
	binary, err := os.Executable()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	quote := func(s string) string {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	script := "#!/bin/sh\nexec /usr/bin/env DEX_FAKE_AGY=1"
	if stateDir != "" {
		script += " DEX_FAKE_AGY_STATE=" + quote(stateDir)
	}
	script += " " + quote(binary) + " -- \"$@\"\n"
	target := filepath.Join(dir, "agy")
	if err := os.WriteFile(target, []byte(script), 0o700); err != nil { //nolint:gosec // The wrapper must be executable by the test process.
		return "", err
	}
	return target, nil
}

// RunCommand is a helper for tests that run the fake agy as a separate process.
func RunCommand(dir, stateDir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(context.Background(), filepath.Join(dir, "agy"), args...) //nolint:gosec // Test helper runs its own wrapper.
	cmd.Env = append(os.Environ(), "DEX_FAKE_AGY_STATE="+stateDir)
	return cmd
}

func loadBehavior(stateDir string) Behavior {
	var behavior Behavior
	if stateDir != "" {
		if data, err := os.ReadFile(filepath.Join(stateDir, "behavior.json")); err == nil { //nolint:gosec // Behavior path is a test fixture path.
			_ = json.Unmarshal(data, &behavior)
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		if data, err := os.ReadFile(filepath.Join(cwd, "fake-agy-behavior.json")); err == nil { //nolint:gosec // Behavior path is a test fixture path.
			_ = json.Unmarshal(data, &behavior)
		}
	}
	return behavior
}

// Run executes the fake Antigravity CLI. It returns the process exit code.
func Run(args []string) int {
	behavior := loadBehavior(os.Getenv("DEX_FAKE_AGY_STATE"))
	if len(args) == 0 {
		return 1
	}
	switch args[0] {
	case "--help", "-h":
		fmt.Println("Usage of agy:")
		fmt.Println("  --conversation  Resume a previous conversation by ID")
		fmt.Println("  --print-timeout Optional time limit for print mode")
		fmt.Println("  --remote-agent  Run conversations using remote agents")
		fmt.Println("Available subcommands:")
		fmt.Println("  acp             Start the Agent Client Protocol (ACP) stdio server")
		return 0
	case "--version":
		version := behavior.Version
		if version == "" {
			version = "1.6.0"
		}
		fmt.Println(version)
		return 0
	case "models":
		if behavior.LoggedOut || behavior.ModelsLoggedOutText {
			fmt.Println("Fetching available models...")
			fmt.Fprintln(os.Stderr, "Error: Please sign in to view available models. Launch the CLI without arguments to sign in.")
			return 1
		}
		fmt.Println("Fetching available models...")
		fmt.Println("Gemini 4 Argon")
		return 0
	case "-p":
		return runPrint(args, behavior)
	case "acp":
		if contains(args, "--login") {
			return runLogin(behavior)
		}
		return runACP(behavior)
	case "conversations":
		if contains(args, "clean") {
			return 0
		}
		return 1
	default:
		fmt.Fprintf(os.Stderr, "fake agy: unsupported arguments %v\n", args)
		return 1
	}
}

func contains(args []string, want string) bool { return slices.Contains(args, want) }

func runPrint(args []string, behavior Behavior) int {
	if len(args) >= 2 && args[1] == "/usage" {
		payload := behavior.Usage
		if payload == nil {
			payload = map[string]any{
				"status": "SUCCESS",
				"command": map[string]any{
					"name": "usage",
					"data": map[string]any{"groups": []any{
						map[string]any{"name": "Gemini Models", "buckets": []any{
							map[string]any{"id": "gemini-weekly", "name": "Weekly Limit Remaining", "window": "weekly", "remaining_fraction": 0.75, "reset_time": "2026-11-19T16:40:24Z"},
							map[string]any{"id": "gemini-5h", "name": "Five Hour Limit Remaining", "window": "5h", "remaining_fraction": 0.5, "reset_time": "2026-11-12T21:40:24Z"},
						}},
					}},
				},
			}
		}
		writeJSON(os.Stdout, payload)
		return 0
	}
	if len(args) >= 2 && args[1] == "/credits" {
		payload := behavior.Credits
		if payload == nil {
			payload = map[string]any{"status": "SUCCESS", "command": map[string]any{"name": "credits", "data": map[string]any{"remaining_credits": 0}}}
		}
		writeJSON(os.Stdout, payload)
		return 0
	}
	return 1
}

func runLogin(behavior Behavior) int {
	url := behavior.LoginURL
	if url == "" {
		url = "https://accounts.google.com/o/oauth2/auth?client_id=synthetic&state=synthetic"
	}
	fmt.Println("Open this link in a browser to log in with Google:")
	fmt.Println()
	fmt.Println("  " + url)
	fmt.Println()
	fmt.Println("Then paste the authorization code, or the full URL of the page you land on, and press Enter:")
	if behavior.LoginNoPrompt {
		return 1
	}
	if behavior.LoginExitError {
		fmt.Println("login failed: invalid_grant")
		return 1
	}
	time.Sleep(30 * time.Second)
	return 1
}

func writeJSON(w *os.File, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		return
	}
	_, _ = w.Write(append(data, '\n'))
}

type server struct {
	behavior   Behavior
	writer     *os.File
	writeMu    sync.Mutex
	sessionID  string
	models     []string
	model      string
	effort     string
	modelMenus map[string][]string
}

func newServer(behavior Behavior) *server {
	models := behavior.Models
	if len(models) == 0 {
		models = []string{"model-a", "model-b"}
	}
	menus := map[string][]string{"model-a": {"low", "medium", "high"}, "model-b": {"low", "high"}}
	maps.Copy(menus, behavior.ModelEfforts)
	selected := models[0]
	if behavior.ModelEfforts != nil {
		for _, model := range models {
			if _, ok := behavior.ModelEfforts[model]; ok {
				selected = model
				break
			}
		}
	}
	effort := "medium"
	if len(menus[selected]) > 0 {
		effort = menus[selected][0]
	}
	session := behavior.SessionID
	if session == "" {
		session = "agy-session-1"
	}
	return &server{behavior: behavior, writer: os.Stdout, sessionID: session, models: models, model: selected, effort: effort, modelMenus: menus}
}

func (s *server) send(value any) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	data, err := json.Marshal(value)
	if err != nil {
		return
	}
	_, _ = s.writer.Write(append(data, '\n'))
}

func (s *server) reply(id json.RawMessage, result any) {
	s.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (s *server) replyError(id json.RawMessage, code int, message string, data string) {
	payload := map[string]any{"code": code, "message": message}
	if data != "" {
		payload["data"] = data
	}
	s.send(map[string]any{"jsonrpc": "2.0", "id": id, "error": payload})
}

func (s *server) update(update any) {
	s.send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
		"sessionId": s.sessionID, "update": update,
	}})
}

func (s *server) logRequest(method string, params json.RawMessage) {
	path := s.behavior.RequestLogFile
	if path == "" {
		return
	}
	if !filepath.IsAbs(path) {
		cwd, _ := os.Getwd()
		path = filepath.Join(cwd, path)
	}
	line := map[string]any{"method": method}
	if len(params) > 0 {
		var value any
		if json.Unmarshal(params, &value) == nil {
			line["params"] = value
		}
	}
	data, _ := json.Marshal(line)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // Request log path is fixed by test behavior.
	if err == nil {
		_, _ = f.Write(append(data, '\n'))
		_ = f.Close()
	}
}

func runACP(behavior Behavior) int {
	s := newServer(behavior)
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 32<<20)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(line, &message) != nil || message.Method == "" {
			continue
		}
		if len(message.ID) == 0 {
			continue
		}
		s.logRequest(message.Method, message.Params)
		s.handle(message.ID, message.Method, message.Params)
	}
	return 0
}

func (s *server) handle(id json.RawMessage, method string, raw json.RawMessage) {
	params := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &params)
	}
	switch method {
	case "initialize":
		caps := map[string]any{
			"loadSession":     true,
			"mcpCapabilities": map[string]any{"http": true},
			"_meta":           map[string]any{"antigravity": map[string]any{"systemPrompt": map[string]any{"append": true}}},
			"sessionCapabilities": map[string]any{
				"list": map[string]any{}, "resume": map[string]any{}, "close": map[string]any{},
			},
			"promptCapabilities": map[string]any{"image": true},
		}
		if s.behavior.NoSystemPromptAppend {
			caps["_meta"] = map[string]any{}
		}
		version := s.behavior.Version
		if version == "" {
			version = "1.6.0"
		}
		s.reply(id, map[string]any{
			"protocolVersion":   1,
			"agentCapabilities": caps,
			"agentInfo":         map[string]any{"name": "Antigravity ACP Server", "version": version},
			"authMethods":       []any{map[string]any{"id": "oauth-personal", "name": "Log in with Google"}},
		})
	case "session/new":
		cwd := stringValue(params["cwd"])
		s.reply(id, map[string]any{
			"sessionId":     s.sessionID,
			"configOptions": s.configOptions(),
		})
		_ = cwd
	case "session/resume", "session/load":
		if s.behavior.ResumeError != nil {
			s.replyError(id, s.behavior.ResumeError.Code, s.behavior.ResumeError.Message, s.behavior.ResumeError.Data)
			return
		}
		s.reply(id, map[string]any{"configOptions": s.configOptions()})
	case "session/list":
		if cursor, ok := params["cursor"].(string); ok && cursor != "" {
			s.reply(id, map[string]any{"sessions": []any{}})
			return
		}
		cwd := s.behavior.SavedCwd
		if cwd == "" {
			cwd, _ = os.Getwd()
		}
		entry := map[string]any{"sessionId": s.sessionID, "cwd": cwd}
		if s.behavior.SessionListCursor {
			s.reply(id, map[string]any{"sessions": []any{}, "nextCursor": "page-2"})
			return
		}
		s.reply(id, map[string]any{"sessions": []any{entry}})
	case "session/set_config_option":
		s.handleSetConfig(id, params)
	case "session/prompt":
		s.handlePrompt(id, params)
	case "session/close":
		if s.behavior.CloseFailure {
			s.replyError(id, -32603, "close failed", "")
			return
		}
		s.reply(id, map[string]any{})
	default:
		s.reply(id, map[string]any{})
	}
}

func (s *server) configOptions() []any {
	options := make([]any, 0, 2)
	if !s.behavior.NoModelOption {
		modelChoices := make([]any, 0, len(s.models))
		for _, model := range s.models {
			modelChoices = append(modelChoices, map[string]any{"value": model, "name": displayModel(model)})
		}
		options = append(options, map[string]any{
			"type": "select", "id": "model", "name": "Model", "category": "model",
			"currentValue": s.model, "options": modelChoices,
		})
	}
	if efforts := s.modelMenus[s.model]; len(efforts) > 0 {
		choices := make([]any, 0, len(efforts))
		for _, effort := range efforts {
			choices = append(choices, map[string]any{"value": effort, "name": effort})
		}
		current := s.effort
		if !contains(efforts, current) {
			current = efforts[0]
		}
		options = append(options, map[string]any{
			"type": "select", "id": "thought_level", "name": "Effort", "category": "thought_level",
			"currentValue": current, "options": choices,
		})
	}
	return options
}

func displayModel(id string) string {
	switch id {
	case "model-a":
		return "Model A"
	case "model-b":
		return "Model B"
	}
	return id
}

func (s *server) handleSetConfig(id json.RawMessage, params map[string]any) {
	configID := stringValue(params["configId"])
	value := stringValue(params["value"])
	switch configID {
	case "model":
		if !contains(s.models, value) {
			s.replyError(id, -32602, "Invalid params", "unknown model "+value)
			return
		}
		s.model = value
		if efforts := s.modelMenus[value]; len(efforts) > 0 && !contains(efforts, s.effort) {
			s.effort = efforts[0]
		}
	case "thought_level":
		if !contains(s.modelMenus[s.model], value) {
			s.replyError(id, -32602, "Invalid params", "unknown thought_level value "+value)
			return
		}
		s.effort = value
	default:
		s.replyError(id, -32602, "Invalid params", "unknown config option "+configID)
		return
	}
	response := map[string]any{"configOptions": s.configOptions()}
	s.reply(id, response)
	if s.behavior.OmitConfigUpdate != configID {
		s.update(map[string]any{"sessionUpdate": "config_option_update", "configOptions": s.configOptions()})
	}
}

func (s *server) handlePrompt(id json.RawMessage, params map[string]any) {
	if s.behavior.PromptDelayMs > 0 {
		time.Sleep(time.Duration(s.behavior.PromptDelayMs) * time.Millisecond)
	}
	if s.behavior.PromptError != nil {
		s.replyError(id, s.behavior.PromptError.Code, s.behavior.PromptError.Message, s.behavior.PromptError.Data)
		return
	}
	var text strings.Builder
	imageCount := 0
	if blocks, ok := params["prompt"].([]any); ok {
		for _, raw := range blocks {
			block, _ := raw.(map[string]any)
			switch stringValue(block["type"]) {
			case "text":
				_, _ = text.WriteString(stringValue(block["text"]))
			case "image":
				imageCount++
			}
		}
	}
	if s.behavior.QuotaNotice {
		s.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "\n⚠ Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 5m.\n"}})
		s.reply(id, map[string]any{"stopReason": "end_turn"})
		return
	}
	reply := s.behavior.PromptText
	if reply == "" {
		reply = "agy reply: " + text.String()
		if imageCount > 0 {
			reply += fmt.Sprintf(" [%d image]", imageCount)
		}
	}
	s.update(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "thinking"}})
	if strings.Contains(text.String(), "tool") {
		s.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-1", "name": "run_command", "kind": "execute", "title": "Run command", "status": "pending", "rawInput": map[string]any{"CommandLine": "echo hi"}})
		s.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call-1", "status": "completed", "rawOutput": map[string]any{"exit_code": 0, "text": "hi"}})
	}
	s.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": reply}})
	s.update(map[string]any{"sessionUpdate": "usage_update", "used": 100, "size": 1000})
	s.reply(id, map[string]any{
		"stopReason": "end_turn",
		"usage": map[string]any{
			"inputTokens": 10, "outputTokens": 5, "totalTokens": 15,
			"thoughtTokens": 2, "cachedReadTokens": 0, "cachedWriteTokens": 0,
		},
	})
}

func stringValue(value any) string {
	s, _ := value.(string)
	return s
}

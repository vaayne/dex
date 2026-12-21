// Package fakecodex provides a test process that behaves like the Codex CLI
// and its app-server. Tests install a wrapper script pointing at the test binary.
package fakecodex

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// WriteWrapper writes a codex command that re-executes the current test binary
// and dispatches to Run before the test runner starts. stateDir is optional and
// may hold a behavior.json file.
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
	script := "#!/bin/sh\nexec /usr/bin/env DEX_FAKE_CODEX=1"
	if stateDir != "" {
		script += " DEX_FAKE_CODEX_STATE=" + quote(stateDir)
	}
	script += " " + quote(binary) + " -- \"$@\"\n"
	target := filepath.Join(dir, "codex")
	if err := os.WriteFile(target, []byte(script), 0o700); err != nil { //nolint:gosec // The wrapper must be executable by the test process.
		return "", err
	}
	return target, nil
}

// Model configures one model/list entry.
type Model struct {
	ID            string   `json:"id"`
	DisplayName   string   `json:"displayName,omitempty"`
	Hidden        bool     `json:"hidden,omitempty"`
	Default       bool     `json:"default,omitempty"`
	EffortLevels  []string `json:"effortLevels,omitempty"`
	DefaultEffort string   `json:"defaultEffort,omitempty"`
}

type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Behavior configures the fake Codex executable.
type Behavior struct {
	Version            string         `json:"version,omitempty"`
	LoggedOut          bool           `json:"loggedOut,omitempty"`
	Models             []Model        `json:"models,omitempty"`
	Config             map[string]any `json:"config,omitempty"`
	AccountType        string         `json:"accountType,omitempty"`
	AccountEmail       string         `json:"accountEmail,omitempty"`
	RequiresOpenaiAuth *bool          `json:"requiresOpenaiAuth,omitempty"`
	RateLimits         map[string]any `json:"rateLimits,omitempty"`
	RateLimitsByID     map[string]any `json:"rateLimitsByLimitId,omitempty"`
	RateLimitsError    *RPCError      `json:"rateLimitsError,omitempty"`
	ModelListError     *RPCError      `json:"modelListError,omitempty"`
	LoginMode          string         `json:"loginMode,omitempty"`
	LoginWaitFile      string         `json:"loginWaitFile,omitempty"`
	LoginURL           string         `json:"loginUrl,omitempty"`
	LoginCode          string         `json:"loginCode,omitempty"`
	FailThreadStart    string         `json:"failThreadStart,omitempty"`
	FailIfMissing      string         `json:"failThreadStartIfMissing,omitempty"`
	TurnFailure        string         `json:"turnFailure,omitempty"`
	ResumeFailure      string         `json:"resumeFailure,omitempty"`
	Silent             *bool          `json:"silent,omitempty"`
	RequestLogFile     string         `json:"requestLogFile,omitempty"`
	RateLimitCountFile string         `json:"rateLimitCountFile,omitempty"`
}

func loadBehavior(stateDir string) Behavior {
	var behavior Behavior
	if stateDir != "" {
		if data, err := os.ReadFile(filepath.Join(stateDir, "behavior.json")); err == nil { //nolint:gosec // Behavior path is a test fixture path.
			_ = json.Unmarshal(data, &behavior)
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		if data, err := os.ReadFile(filepath.Join(cwd, "fake-codex-behavior.json")); err == nil { //nolint:gosec // Behavior path is a test fixture path.
			_ = json.Unmarshal(data, &behavior)
		}
	}
	return behavior
}

type server struct {
	behavior Behavior
	stateDir string
	cwd      string

	writer  io.Writer
	writeMu sync.Mutex

	sessionID string
	phase     string
	turnSeq   int
}

func writeJSON(w io.Writer, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = w.Write(append(data, '\n'))
	return err
}

func (s *server) send(message any) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = writeJSON(s.writer, message)
}

func (s *server) reply(id json.RawMessage, result any) {
	s.send(map[string]any{"id": id, "result": result})
}

func (s *server) replyError(id json.RawMessage, code int, message string) {
	s.send(map[string]any{"id": id, "error": map[string]any{"code": code, "message": message}})
}

func (s *server) notify(method string, params any) {
	s.send(map[string]any{"method": method, "params": params})
}

// Run executes the fake Codex CLI. It returns the process exit code.
func Run(args []string) int {
	behavior := loadBehavior(os.Getenv("DEX_FAKE_CODEX_STATE"))
	stateDir := os.Getenv("DEX_FAKE_CODEX_STATE")
	if len(args) == 0 {
		return 1
	}
	switch args[0] {
	case "--version":
		version := behavior.Version
		if version == "" {
			version = "0.179.0"
		}
		fmt.Println("codex-cli " + version)
		return 0
	case "app-server":
		if len(args) > 1 && (args[1] == "--help" || args[1] == "-h") {
			fmt.Println("Usage: codex app-server [OPTIONS] [COMMAND]")
			return 0
		}
		return runAppServer(behavior, stateDir)
	case "login":
		if len(args) > 1 && args[1] == "status" {
			if behavior.LoggedOut {
				fmt.Fprintln(os.Stderr, "Not logged in")
				return 1
			}
			fmt.Println("Logged in using ChatGPT")
			return 0
		}
		return 1
	default:
		fmt.Fprintf(os.Stderr, "fake codex: unsupported arguments %v\n", args)
		return 1
	}
}

func runAppServer(behavior Behavior, stateDir string) int {
	cwd, _ := os.Getwd()
	s := &server{behavior: behavior, stateDir: stateDir, cwd: cwd, writer: os.Stdout}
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
		if json.Unmarshal(line, &message) != nil {
			continue
		}
		if message.Method == "" {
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

func (s *server) logRequest(method string, params json.RawMessage) {
	path := s.behavior.RequestLogFile
	if path == "" {
		return
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.cwd, path)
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

func (s *server) handle(id json.RawMessage, method string, raw json.RawMessage) {
	switch method {
	case "initialize":
		s.reply(id, map[string]any{})
	case "initialized":
	case "thread/start", "thread/resume", "thread/fork":
		s.handleThread(id, method, raw)
	case "turn/start":
		s.handleTurn(id, raw)
	case "model/list":
		s.handleModels(id)
	case "config/read":
		config := s.behavior.Config
		if config == nil {
			config = map[string]any{"model": "default"}
		}
		s.reply(id, map[string]any{"config": config})
	case "account/read":
		s.handleAccountRead(id)
	case "account/rateLimits/read":
		s.handleRateLimits(id)
	case "account/login/start":
		s.handleLoginStart(id)
	default:
		s.reply(id, map[string]any{})
	}
}

func decodeObject(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func stringFrom(v any) string {
	s, _ := v.(string)
	return s
}

func (s *server) handleThread(id json.RawMessage, method string, raw json.RawMessage) {
	params := decodeObject(raw)
	if s.behavior.FailThreadStart != "" {
		s.replyError(id, -32000, s.behavior.FailThreadStart)
		return
	}
	if s.behavior.FailIfMissing != "" {
		path := s.behavior.FailIfMissing
		if !filepath.IsAbs(path) {
			path = filepath.Join(s.cwd, path)
		}
		if _, err := os.Stat(path); err != nil {
			s.replyError(id, -32000, "offline")
			return
		}
	}
	if method == "thread/resume" {
		if s.behavior.ResumeFailure != "" {
			s.replyError(id, -32000, s.behavior.ResumeFailure)
			return
		}
		s.sessionID = stringFrom(params["threadId"])
		s.phase = "loaded"
	} else {
		s.phase = "new"
		if configured, err := os.ReadFile(filepath.Join(s.cwd, "cli-session-id")); err == nil && strings.TrimSpace(string(configured)) != "" && fileExists(filepath.Join(s.cwd, "cli-capture-mcp")) {
			s.sessionID = strings.TrimSpace(string(configured))
		} else {
			s.sessionID = fmt.Sprintf("session-%d", os.Getpid())
		}
	}
	if s.sessionID == "" {
		s.sessionID = fmt.Sprintf("session-%d", os.Getpid())
	}
	s.captureThread(params)
	s.reply(id, map[string]any{"thread": map[string]any{"id": s.sessionID}})
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (s *server) captureThread(params map[string]any) {
	if prompt, ok := params["developerInstructions"].(string); ok {
		_ = os.WriteFile(filepath.Join(s.cwd, "cli-system"), []byte(prompt), 0o600)
	}
	if !fileExists(filepath.Join(s.cwd, "cli-capture-mcp")) {
		return
	}
	_ = os.WriteFile(filepath.Join(s.cwd, "cli-session-id"), []byte(s.sessionID), 0o600)
	entries := []map[string]any{}
	if config, ok := params["config"].(map[string]any); ok {
		if servers, ok := config["mcp_servers"].(map[string]any); ok {
			for name, value := range servers {
				server, _ := value.(map[string]any)
				entry := map[string]any{"name": name}
				maps.Copy(entry, server)
				entries = append(entries, entry)
			}
		}
	}
	data, _ := json.Marshal(entries)
	_ = os.WriteFile(filepath.Join(s.cwd, "cli-mcp"), data, 0o600)
}

func (s *server) handleTurn(id json.RawMessage, raw json.RawMessage) {
	params := decodeObject(raw)
	threadID := stringFrom(params["threadId"])
	if threadID == "" {
		threadID = s.sessionID
	}
	s.turnSeq++
	turnID := fmt.Sprintf("turn-%d", s.turnSeq)
	prompt := ""
	if input, ok := params["input"].([]any); ok {
		parts := []string{}
		imageIndex := 0
		for _, item := range input {
			entry, _ := item.(map[string]any)
			switch stringFrom(entry["type"]) {
			case "text":
				parts = append(parts, stringFrom(entry["text"]))
			case "localImage":
				imageIndex++
				if path := stringFrom(entry["path"]); path != "" {
					if data, err := os.ReadFile(path); err == nil { //nolint:gosec // Test fixture image path from Codex input.
						_ = os.WriteFile(filepath.Join(s.cwd, fmt.Sprintf("cli-image-%d", imageIndex)), data, 0o600) //nolint:gosec // Test fixture output under the working directory.
					}
				}
			}
		}
		prompt = strings.Join(parts, "\n")
	}
	if prompt != "" {
		f, err := os.OpenFile(filepath.Join(s.cwd, "cli-prompts"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err == nil {
			_, _ = f.WriteString(prompt + "\n")
			_ = f.Close()
		}
	}
	if s.behavior.TurnFailure != "" {
		s.reply(id, map[string]any{"turn": map[string]any{"id": turnID}})
		s.notify("turn/started", map[string]any{"threadId": threadID, "turn": map[string]any{"id": turnID}})
		s.notify("error", map[string]any{"threadId": threadID, "error": map[string]any{"message": s.behavior.TurnFailure}})
		s.notify("turn/completed", map[string]any{"threadId": threadID, "turn": map[string]any{
			"id": turnID, "status": "failed", "error": map[string]any{"message": s.behavior.TurnFailure},
		}})
		return
	}
	s.reply(id, map[string]any{"turn": map[string]any{"id": turnID}})
	s.waitRelease()
	s.notify("turn/started", map[string]any{"threadId": threadID, "turn": map[string]any{"id": turnID}})
	silent := strings.Contains(prompt, "silent")
	if s.behavior.Silent != nil {
		silent = *s.behavior.Silent
	}
	if !silent {
		reply := s.replyText(prompt)
		s.notify("item/agentMessage/delta", map[string]any{
			"threadId": threadID, "turnId": turnID, "itemId": "message-1", "delta": reply,
		})
	}
	s.notify("turn/completed", map[string]any{"threadId": threadID, "turn": map[string]any{
		"id": turnID, "status": "completed",
	}})
}

func (s *server) replyText(prompt string) string {
	line := prompt
	if index := strings.IndexByte(line, '\n'); index >= 0 {
		line = line[:index]
	}
	line = strings.NewReplacer(`"`, "", `\`, "").Replace(line)
	if len(line) > 120 {
		line = line[:120]
	}
	return s.phase + ": " + line
}

func (s *server) waitRelease() {
	if !fileExists(filepath.Join(s.cwd, "cli-capture-mcp")) {
		return
	}
	gate := filepath.Join(s.cwd, "cli-release")
	info, err := os.Stat(gate)
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		return
	}
	release, err := os.OpenFile(gate, os.O_RDONLY, 0) //nolint:gosec // Test fixture release path under the working directory.
	if err != nil {
		return
	}
	defer func() { _ = release.Close() }()
	scanner := bufio.NewScanner(release)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "release" {
			return
		}
		path := line
		if !filepath.IsAbs(path) {
			path = filepath.Join(s.cwd, path)
		}
		data, err := os.ReadFile(path) //nolint:gosec // Test fixture path under the working directory.
		if err == nil {
			_ = os.WriteFile(filepath.Join(s.cwd, "cli-skill-proof"), data, 0o600) //nolint:gosec // Test fixture output under the working directory.
		} else {
			_ = os.WriteFile(filepath.Join(s.cwd, "cli-skill-proof"), []byte("missing"), 0o600) //nolint:gosec // Test fixture output under the working directory.
		}
	}
}

func (s *server) handleModels(id json.RawMessage) {
	if s.behavior.ModelListError != nil {
		s.replyError(id, s.behavior.ModelListError.Code, s.behavior.ModelListError.Message)
		return
	}
	models := s.behavior.Models
	if models == nil {
		models = []Model{
			{ID: "default", DisplayName: "default", Default: true},
			{ID: "model-a", DisplayName: "model-a"},
		}
	}
	data := make([]map[string]any, 0, len(models))
	for _, model := range models {
		entry := map[string]any{"model": model.ID, "isDefault": model.Default, "hidden": model.Hidden}
		if model.DisplayName != "" {
			entry["displayName"] = model.DisplayName
		}
		if len(model.EffortLevels) > 0 {
			efforts := make([]map[string]any, 0, len(model.EffortLevels))
			for _, level := range model.EffortLevels {
				efforts = append(efforts, map[string]any{"reasoningEffort": level})
			}
			entry["supportedReasoningEfforts"] = efforts
		}
		if model.DefaultEffort != "" {
			entry["defaultReasoningEffort"] = model.DefaultEffort
		}
		data = append(data, entry)
	}
	s.reply(id, map[string]any{"data": data})
}

func (s *server) handleAccountRead(id json.RawMessage) {
	result := map[string]any{}
	accountType := s.behavior.AccountType
	if accountType == "" {
		accountType = "chatgpt"
	}
	if accountType == "none" {
		result["account"] = nil
	} else {
		account := map[string]any{"type": accountType}
		if accountType == "chatgpt" {
			email := s.behavior.AccountEmail
			if email == "" {
				email = "fixture@example.test"
			}
			account["email"] = email
		}
		result["account"] = account
	}
	if s.behavior.RequiresOpenaiAuth != nil {
		result["requiresOpenaiAuth"] = *s.behavior.RequiresOpenaiAuth
	} else {
		result["requiresOpenaiAuth"] = true
	}
	s.reply(id, result)
}

func (s *server) handleRateLimits(id json.RawMessage) {
	if s.behavior.RateLimitCountFile != "" {
		path := s.behavior.RateLimitCountFile
		if !filepath.IsAbs(path) {
			path = filepath.Join(s.cwd, path)
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // Request log path is fixed by test behavior.
		if err == nil {
			_, _ = f.WriteString("x\n")
			_ = f.Close()
		}
	}
	if s.behavior.RateLimitsError != nil {
		s.replyError(id, s.behavior.RateLimitsError.Code, s.behavior.RateLimitsError.Message)
		return
	}
	result := map[string]any{}
	if s.behavior.RateLimits != nil {
		result["rateLimits"] = s.behavior.RateLimits
	}
	if s.behavior.RateLimitsByID != nil {
		result["rateLimitsByLimitId"] = s.behavior.RateLimitsByID
	}
	if len(result) == 0 {
		result["rateLimits"] = map[string]any{
			"limitId": "codex", "planType": "fixture",
			"primary": map[string]any{"usedPercent": 0, "windowDurationMins": 60},
		}
	}
	s.reply(id, result)
}

func (s *server) handleLoginStart(id json.RawMessage) {
	switch s.behavior.LoginMode {
	case "unsupported":
		s.replyError(id, -32601, "Method not found")
		return
	case "fail":
		s.reply(id, map[string]any{"loginId": "login-1", "verificationUrl": "https://example.test/device", "userCode": "A1-B2"})
		go func() {
			time.Sleep(100 * time.Millisecond)
			s.notify("account/login/completed", map[string]any{"loginId": "login-1", "success": false, "error": "bad credentials"})
		}()
		return
	}
	url := s.behavior.LoginURL
	if url == "" {
		url = "https://example.test/device"
	}
	code := s.behavior.LoginCode
	if code == "" {
		code = "A1-B2"
	}
	s.reply(id, map[string]any{"loginId": "login-1", "verificationUrl": url, "userCode": code})
	go func() {
		waitFile := s.behavior.LoginWaitFile
		if waitFile != "" && !filepath.IsAbs(waitFile) {
			waitFile = filepath.Join(s.cwd, waitFile)
		}
		if waitFile != "" {
			for range 1500 {
				if _, err := os.Stat(waitFile); err == nil {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
		} else {
			time.Sleep(150 * time.Millisecond)
		}
		s.notify("account/login/completed", map[string]any{"loginId": "login-1", "success": true})
	}()
}

// RunCommand is a small helper for tests that run the fake Codex as a separate process.
func RunCommand(dir, stateDir string) *exec.Cmd {
	cmd := exec.CommandContext(context.Background(), filepath.Join(dir, "codex"), "--version") //nolint:gosec // Test helper runs its own wrapper.
	cmd.Env = append(os.Environ(), "DEX_FAKE_CODEX_STATE="+stateDir)
	return cmd
}

// NamedPipeExists reports whether path exists as a named pipe; useful in tests.
func NamedPipeExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode()&os.ModeNamedPipe != 0
}

package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/testutil/fakeagy"
)

func writeFakeAgy(t *testing.T, behavior *fakeagy.Behavior) string {
	t.Helper()
	bin, state := t.TempDir(), t.TempDir()
	if _, err := fakeagy.WriteWrapper(bin, state); err != nil {
		t.Fatal(err)
	}
	if behavior != nil {
		data, err := json.Marshal(behavior)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(state, "behavior.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return bin
}

func TestUserDiscoversAndSetsUpAntigravity(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	bin := writeFakeAgy(t, &fakeagy.Behavior{LoggedOut: true})
	catalog := &Catalog{hostEnv: newToolEnv(home, map[string]string{"PATH": bin, "HOME": home}, nil)}
	const runnerID = "local"
	runtimes, err := catalog.OARRuntimes(t.Context(), runnerID)
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(runtimes, func(runtime OARRuntime) bool { return runtime.ID == "antigravity" })
	if index < 0 {
		t.Fatalf("runtimes = %+v", runtimes)
	}
	want := OARRuntime{ID: "antigravity", Installation: "available", Version: "1.6.0", Command: filepath.Join(bin, "agy"), Status: "logged_out"}
	if runtimes[index] != want {
		t.Fatalf("antigravity runtime = %+v, want %+v", runtimes[index], want)
	}
	var events []OAREvent
	emit := func(event OAREvent) error {
		events = append(events, event)
		return nil
	}
	if err := catalog.SetupOAR(t.Context(), runnerID, "install", "antigravity", "", emit); err != nil || len(events) != 0 {
		t.Fatalf("install = %v, events = %+v", err, events)
	}
	if err := catalog.SetupOAR(t.Context(), runnerID, "login", "antigravity", "", emit); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Kind != "auth_url" || !strings.HasPrefix(events[0].URL, "https://accounts.google.com/") ||
		events[1].Kind != "manual" {
		t.Fatalf("login events = %+v", events)
	}
}

func TestUserRunsAntigravityWithModelsQuotaAndResume(t *testing.T) {
	t.Parallel()
	logPath := filepath.Join(t.TempDir(), "requests.jsonl")
	bin := writeFakeAgy(t, &fakeagy.Behavior{RequestLogFile: logPath})
	path := bin + string(os.PathListSeparator) + os.Getenv("PATH")
	a := coreEngine(t, Config{CLITimeout: 15 * time.Second, BaseEnv: map[string]string{"PATH": path}})
	provider := ProviderSettings{ID: "test-antigravity", API: "oar", Command: "oar", Args: "antigravity"}
	op, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{provider})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatal(failures, err)
	}
	models, err := a.Catalog.ListProviderModels(t.Context(), provider)
	if err != nil || len(models) != 2 || models[0].ID != "model-a" || models[1].ID != "model-b" || !models[0].SupportsImages {
		t.Fatalf("models = %+v, %v", models, err)
	}
	quota, err := a.Catalog.CLIQuota(t.Context(), provider.ID)
	if err != nil || !quota.Supported || len(quota.Windows) != 2 || quota.Windows[0].Label != "Gemini Models · Weekly Limit" ||
		quota.Windows[0].UsedPercent != 25 {
		t.Fatalf("quota = %+v, %v", quota, err)
	}

	project := t.TempDir()
	b, err := a.pinCLI(t.Context(), project)
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = "oar", "antigravity"
	b.bridge = &cliBridge{command: "dex", url: "http://example.invalid", token: "test-value", routing: "bridge enabled"}
	target := &CLITarget{Model: ModelRef{Provider: provider.ID, ModelID: "model-a"}, Instructions: "bot instructions"}
	prompt := CLIPrompt{Request: CLIRequest{Target: target, Text: "hello"}}
	var streamed strings.Builder
	if _, failure := a.PromptCLI(t.Context(), b, prompt, CLIStream{OnText: func(delta string) { streamed.WriteString(delta) }}, fixtureCLIHooks(&b)); failure != "" {
		t.Fatalf("prompt failed: %s", failure)
	}
	if !strings.Contains(streamed.String(), "agy reply: hello") || b.ExternalID != "agy-session-1" {
		t.Fatalf("streamed=%q externalID=%q", streamed.String(), b.ExternalID)
	}
	requests := readAgyRequestLog(t, logPath)
	var newSession map[string]any
	for _, request := range requests {
		if request["method"] == "session/new" {
			newSession, _ = request["params"].(map[string]any)
		}
	}
	wantCwd, err := filepath.EvalSymlinks(project)
	if err != nil {
		t.Fatal(err)
	}
	if newSession == nil || newSession["cwd"] != wantCwd {
		t.Fatalf("session/new = %v", newSession)
	}
	meta, _ := newSession["_meta"].(map[string]any)
	native, _ := meta["antigravity"].(map[string]any)
	systemPrompt, _ := native["systemPrompt"].(map[string]any)
	appendText, _ := systemPrompt["append"].(string)
	if !strings.Contains(appendText, "bot instructions") || !strings.Contains(appendText, "bridge enabled") {
		t.Fatalf("session/new meta = %v", newSession["_meta"])
	}
	servers, _ := newSession["mcpServers"].([]any)
	if len(servers) != 1 {
		t.Fatalf("session/new mcpServers = %v", newSession["mcpServers"])
	}
	server, _ := servers[0].(map[string]any)
	args, _ := server["args"].([]any)
	if server["name"] != "dex" || !slices.Contains(args, "--token-file") {
		t.Fatalf("session/new MCP bridge = %v", server)
	}

	// Resume uses the saved native session through Go OAR as well.
	b.ProcessGroup = 0
	prompt.Request.Text = "second"
	if _, failure := a.PromptCLI(t.Context(), b, prompt, CLIStream{}, fixtureCLIHooks(&b)); failure != "" {
		t.Fatalf("resume failed: %s", failure)
	}
	requests = readAgyRequestLog(t, logPath)
	methods := make([]string, 0, len(requests))
	for _, request := range requests {
		methods = append(methods, request["method"].(string))
	}
	if !slices.Contains(methods, "session/list") || !slices.Contains(methods, "session/resume") {
		t.Fatalf("resume requests = %v", methods)
	}
}

func TestUserRetriesAntigravityResumeInAnotherDirectory(t *testing.T) {
	t.Parallel()
	bin := writeFakeAgy(t, &fakeagy.Behavior{SavedCwd: "/somewhere/else"})
	path := bin + string(os.PathListSeparator) + os.Getenv("PATH")
	a := coreEngine(t, Config{CLITimeout: 15 * time.Second, BaseEnv: map[string]string{"PATH": path}})
	provider := ProviderSettings{ID: "retry-antigravity", API: "oar", Command: "oar", Args: "antigravity", Models: []string{"model-a"}}
	if _, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{provider}); err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	b, err := a.pinCLI(t.Context(), project)
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime, b.ExternalID = "oar", "antigravity", "agy-session-1"
	target := &CLITarget{Model: ModelRef{Provider: provider.ID, ModelID: "model-a"}}
	prompt := CLIPrompt{Request: CLIRequest{Target: target, Text: "hello"}}
	hooks := fixtureCLIHooks(&b)
	replaced := false
	originalReplace := hooks.ReplaceSession
	hooks.ReplaceSession = func(ctx context.Context, id string) error {
		replaced = id == "agy-session-1"
		return originalReplace(ctx, id)
	}
	if _, failure := a.PromptCLI(t.Context(), b, prompt, CLIStream{}, hooks); failure != "" {
		t.Fatalf("fresh retry failed: %s", failure)
	}
	if !replaced {
		t.Fatal("resume refusal did not reset the saved session")
	}
}

func TestUserGetsAntigravityTurnFailureThroughEngine(t *testing.T) {
	t.Parallel()
	bin := writeFakeAgy(t, &fakeagy.Behavior{PromptError: &fakeagy.RPCError{Code: -32000, Message: "Authentication required"}})
	path := bin + string(os.PathListSeparator) + os.Getenv("PATH")
	a := coreEngine(t, Config{CLITimeout: 15 * time.Second, BaseEnv: map[string]string{"PATH": path}})
	provider := ProviderSettings{ID: "fail-antigravity", API: "oar", Command: "oar", Args: "antigravity", Models: []string{"model-a"}}
	if _, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{provider}); err != nil {
		t.Fatal(err)
	}
	b, err := a.pinCLI(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = "oar", "antigravity"
	target := &CLITarget{Model: ModelRef{Provider: provider.ID, ModelID: "model-a"}}
	_, failure := a.PromptCLI(t.Context(), b, CLIPrompt{Request: CLIRequest{Target: target, Text: "fail"}}, CLIStream{}, fixtureCLIHooks(&b))
	if failure == "" || !strings.Contains(failure, "Authentication required") || b.ExternalID != "" || b.ProcessGroup != 0 {
		t.Fatalf("failure=%q session=%q group=%d", failure, b.ExternalID, b.ProcessGroup)
	}
}

func readAgyRequestLog(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal(err)
		}
		out = append(out, row)
	}
	return out
}

func TestUserRunsAntigravityOnRemoteRunner(t *testing.T) {
	t.Parallel()
	logPath := filepath.Join(t.TempDir(), "requests.jsonl")
	bin := writeFakeAgy(t, &fakeagy.Behavior{RequestLogFile: logPath})
	a := coreEngine(t, Config{CLITimeout: 15 * time.Second})
	a.Catalog.cliRunners = newCLIRunnerWithPath(t, bin).Runners()
	provider := ProviderSettings{ID: "remote-antigravity", API: "oar", Command: "oar", Args: "antigravity", RunnerID: "remote"}
	op, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{provider})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatal(failures, err)
	}
	models, err := a.Catalog.ListProviderModels(t.Context(), provider)
	if err != nil || len(models) != 2 || models[0].ID != "model-a" {
		t.Fatalf("remote models = %+v, %v", models, err)
	}
	b, err := a.PinCLITurn(t.Context(), "remote", "bot", 1, CLITarget{RunnerID: "remote", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = "oar", "antigravity"
	target := &CLITarget{Model: ModelRef{Provider: provider.ID, ModelID: "model-a"}, Instructions: "bot instructions"}
	prompt := CLIPrompt{Request: CLIRequest{Target: target, Text: "hello remote"}}
	var streamed strings.Builder
	if _, failure := a.PromptCLI(t.Context(), b, prompt, CLIStream{OnText: func(delta string) { streamed.WriteString(delta) }}, fixtureCLIHooks(&b)); failure != "" {
		t.Fatalf("remote prompt failed: %s", failure)
	}
	if !strings.Contains(streamed.String(), "agy reply: hello remote") || b.ExternalID != "agy-session-1" {
		t.Fatalf("streamed=%q externalID=%q", streamed.String(), b.ExternalID)
	}
	requests := readAgyRequestLog(t, logPath)
	methods := make([]string, 0, len(requests))
	for _, request := range requests {
		methods = append(methods, request["method"].(string))
	}
	if !slices.Contains(methods, "session/new") || !slices.Contains(methods, "session/prompt") {
		t.Fatalf("remote request methods = %v", methods)
	}
	b.ProcessGroup = 0
	prompt.Request.Text = "second remote"
	if _, failure := a.PromptCLI(t.Context(), b, prompt, CLIStream{}, fixtureCLIHooks(&b)); failure != "" {
		t.Fatalf("remote resume failed: %s", failure)
	}
	requests = readAgyRequestLog(t, logPath)
	methods = methods[:0]
	for _, request := range requests {
		methods = append(methods, request["method"].(string))
	}
	if !slices.Contains(methods, "session/resume") {
		t.Fatalf("remote resume methods = %v", methods)
	}
}

func TestGoAntigravityOARProcessCancelsOnContext(t *testing.T) {
	t.Parallel()
	bin := writeFakeAgy(t, &fakeagy.Behavior{PromptDelayMs: 10000})
	path := bin + string(os.PathListSeparator) + os.Getenv("PATH")
	a := coreEngine(t, Config{CLITimeout: 15 * time.Second, BaseEnv: map[string]string{"PATH": path}})
	provider := ProviderSettings{ID: "cancel-antigravity", API: "oar", Command: "oar", Args: "antigravity", Models: []string{"model-a"}}
	if _, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{provider}); err != nil {
		t.Fatal(err)
	}
	b, err := a.pinCLI(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = "oar", "antigravity"
	target := &CLITarget{Model: ModelRef{Provider: provider.ID, ModelID: "model-a"}}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	done := make(chan string, 1)
	go func() {
		_, failure := a.PromptCLI(ctx, b, CLIPrompt{Request: CLIRequest{Target: target, Text: "wait"}}, CLIStream{}, fixtureCLIHooks(&b))
		done <- failure
	}()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("Go OAR Antigravity prompt did not cancel")
	}
}

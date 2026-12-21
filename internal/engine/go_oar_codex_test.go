package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFakeGoOARProvider(t *testing.T, dir, logPath string) string {
	t.Helper()
	oarPath := filepath.Join(dir, "oar")
	oarScript := `#!/bin/sh
if [ "$1" = installation ]; then
  echo '[{"runtimeId":"codex","installation":{"kind":"available"},"capabilities":{"images":true,"mcpTransports":["stdio"]}}]'
  exit 0
fi
if [ "$1" = models ]; then
  echo '[{"runtimeId":"codex","models":{"kind":"ok","models":[{"id":"m","default":true,"displayName":"Model"}]}}]'
  exit 0
fi
if [ "$1" = run ]; then
  echo oar-node-run >> "` + logPath + `.oar"
  exit 1
fi
echo '[]'
`
	if err := os.WriteFile(oarPath, []byte(oarScript), 0o700); err != nil {
		t.Fatal(err)
	}
	codexPath := filepath.Join(dir, "codex")
	codexScript := `#!/bin/sh
case "$*" in
  "--version") echo "codex-cli 0.179.0"; exit 0;;
  "app-server --help") echo "Usage: codex app-server [OPTIONS]"; exit 0;;
  "login status") echo "Logged in using ChatGPT"; exit 0;;
esac
log="` + logPath + `"
printf 'codex-args:%s\n' "$*" >> "$log"
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      echo '{"id":1,"result":{}}'
      ;;
    *'"method":"initialized"'*)
      ;;
    *'"method":"thread/start"'*)
      printf 'thread/start:%s\n' "$line" >> "$log"
      echo '{"id":2,"result":{"thread":{"id":"thread-go-1"}}}'
      ;;
    *'"method":"thread/resume"'*)
      printf 'thread/resume:%s\n' "$line" >> "$log"
      echo '{"id":2,"result":{"thread":{"id":"thread-go-1"}}}'
      ;;
    *'"method":"turn/start"'*)
      printf 'turn/start:%s\n' "$line" >> "$log"
      echo '{"id":3,"result":{"turn":{"id":"turn-1"}}}'
      printf '%s\n' '{"method":"turn/started","params":{"threadId":"thread-go-1","turn":{"id":"turn-1"}}}'
      printf '%s\n' '{"method":"item/agentMessage/delta","params":{"threadId":"thread-go-1","turnId":"turn-1","itemId":"m1","delta":"gocodex reply"}}'
      printf '%s\n' '{"method":"turn/completed","params":{"threadId":"thread-go-1","turn":{"id":"turn-1","status":"completed"}}}'
      ;;
  esac
done
`
	if err := os.WriteFile(codexPath, []byte(codexScript), 0o700); err != nil {
		t.Fatal(err)
	}
	return oarPath
}

func TestGoCodexOARDrivesEnginePromptAndResume(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "provider.log")
	oarPath := writeFakeGoOARProvider(t, dir, logPath)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	a := coreEngine(t, Config{CLITimeout: 15 * time.Second, BaseEnv: map[string]string{"PATH": dir + string(os.PathListSeparator) + os.Getenv("PATH")}})
	op, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{{ID: "test-go-codex", API: "oar", Command: oarPath, Args: "codex", Models: []string{"m"}}})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatal(failures, err)
	}
	b, err := a.pinCLI(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = oarPath, "codex"
	target := &CLITarget{Model: ModelRef{Provider: "test-go-codex", ModelID: "m"}, Instructions: "bot instructions"}
	prompt := CLIPrompt{Request: CLIRequest{Target: target, Text: "hello go oar"}}
	var streamed strings.Builder
	stream := CLIStream{OnText: func(delta string) { streamed.WriteString(delta) }}
	if _, failure := a.PromptCLI(t.Context(), b, prompt, stream, fixtureCLIHooks(&b)); failure != "" {
		t.Fatalf("first prompt failed: %s", failure)
	}
	if !strings.Contains(streamed.String(), "gocodex reply") {
		t.Fatalf("streamed text = %q", streamed.String())
	}
	if b.ExternalID != "thread-go-1" {
		t.Fatalf("external id = %q", b.ExternalID)
	}
	if _, err := os.Stat(logPath + ".oar"); !os.IsNotExist(err) {
		t.Fatal("Node OAR run stub was executed")
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	if !strings.Contains(log, `codex-args:app-server -c sandbox_mode="danger-full-access" --listen stdio://`) {
		t.Fatalf("codex app-server args = %s", log)
	}
	if !strings.Contains(log, `thread/start:{`) || !strings.Contains(log, `"developerInstructions":"bot instructions`) || !strings.Contains(log, `"model":"m"`) {
		t.Fatalf("thread/start request = %s", log)
	}
	if strings.Contains(log, "thread/resume:{") {
		t.Fatalf("fresh prompt used thread/resume: %s", log)
	}

	// Resume the saved external id through Go OAR; the Node OAR stub still never runs.
	b.ProcessGroup = 0
	prompt.Request.Text = "second turn"
	if _, failure := a.PromptCLI(t.Context(), b, prompt, CLIStream{}, fixtureCLIHooks(&b)); failure != "" {
		t.Fatalf("resume prompt failed: %s", failure)
	}
	data, err = os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	log = string(data)
	if !strings.Contains(log, `thread/resume:{`) || !strings.Contains(log, `"threadId":"thread-go-1"`) {
		t.Fatalf("resume request = %s", log)
	}
	if _, err := os.Stat(logPath + ".oar"); !os.IsNotExist(err) {
		t.Fatal("Node OAR run stub was executed on resume")
	}
}

func TestGoCodexOARProcessCancelsOnContext(t *testing.T) {
	dir := t.TempDir()
	oarPath := filepath.Join(dir, "oar")
	if err := os.WriteFile(oarPath, []byte("#!/bin/sh\necho '[]'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	codex := filepath.Join(dir, "codex")
	script := `#!/bin/sh
case "$*" in
  "--version") echo "codex-cli 0.179.0"; exit 0;;
  "app-server --help") echo "Usage: codex app-server [OPTIONS]"; exit 0;;
  "login status") echo "Logged in using ChatGPT"; exit 0;;
esac
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*) echo '{"id":1,"result":{}}';;
    *'"method":"thread/start"'*) echo '{"id":2,"result":{"thread":{"id":"thread-cancel"}}}';;
    *'"method":"turn/start"'*) echo '{"id":3,"result":{"turn":{"id":"turn-1"}}}'; sleep 30;;
  esac
done
`
	if err := os.WriteFile(codex, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	a := coreEngine(t, Config{CLITimeout: 15 * time.Second, BaseEnv: map[string]string{"PATH": dir + string(os.PathListSeparator) + os.Getenv("PATH")}})
	b, err := a.pinCLI(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = oarPath, "codex"
	target := &CLITarget{Model: ModelRef{Provider: "test-go-codex", ModelID: "m"}}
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
		t.Fatal("Go OAR prompt did not cancel")
	}
}

func TestGoCodexOARDrivesRemoteRunnerPrompt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "provider.log")
	oarPath := writeFakeGoOARProvider(t, dir, logPath)

	a := coreEngine(t, Config{CLITimeout: 15 * time.Second})
	a.Catalog.cliRunners = newCLIRunnerWithPath(t, dir).Runners()
	op, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{{ID: "test-go-codex", API: "oar", Command: oarPath, Args: "codex", RunnerID: "remote", Models: []string{"m"}}})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatal(failures, err)
	}
	b, err := a.PinCLITurn(t.Context(), "remote", "bot", 1, CLITarget{RunnerID: "remote", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = oarPath, "codex"
	target := &CLITarget{Model: ModelRef{Provider: "test-go-codex", ModelID: "m"}, Instructions: "bot instructions"}
	prompt := CLIPrompt{Request: CLIRequest{Target: target, Text: "hello remote go oar"}}
	var streamed strings.Builder
	stream := CLIStream{OnText: func(delta string) { streamed.WriteString(delta) }}
	if _, failure := a.PromptCLI(t.Context(), b, prompt, stream, fixtureCLIHooks(&b)); failure != "" {
		t.Fatalf("remote prompt failed: %s", failure)
	}
	if !strings.Contains(streamed.String(), "gocodex reply") || b.ExternalID != "thread-go-1" {
		t.Fatalf("streamed=%q externalID=%q", streamed.String(), b.ExternalID)
	}
	if _, err := os.Stat(logPath + ".oar"); !os.IsNotExist(err) {
		t.Fatal("Node OAR run stub was executed on the Runner")
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	if !strings.Contains(log, `codex-args:app-server -c sandbox_mode="danger-full-access" --listen stdio://`) || !strings.Contains(log, `thread/start:{`) || !strings.Contains(log, `"developerInstructions":"bot instructions`) {
		t.Fatalf("codex app-server request log = %s", log)
	}

	b.ProcessGroup = 0
	prompt.Request.Text = "second remote turn"
	if _, failure := a.PromptCLI(t.Context(), b, prompt, CLIStream{}, fixtureCLIHooks(&b)); failure != "" {
		t.Fatalf("remote resume failed: %s", failure)
	}
	data, err = os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if log = string(data); !strings.Contains(log, `thread/resume:{`) || !strings.Contains(log, `"threadId":"thread-go-1"`) {
		t.Fatalf("resume request = %s", log)
	}
	if _, err := os.Stat(logPath + ".oar"); !os.IsNotExist(err) {
		t.Fatal("Node OAR run stub was executed on resume")
	}
}

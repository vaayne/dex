package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestGoCodexOARRealMacMini runs the real Codex app-server through the engine
// Go OAR path. It is opt-in on a logged-in machine:
//
//	DEX_REAL_CODEX_MACMINI=1 go test ./internal/engine -run TestGoCodexOARRealMacMini -count=1 -v
func TestGoCodexOARRealMacMini(t *testing.T) {
	if os.Getenv("DEX_REAL_CODEX_MACMINI") != "1" {
		t.Skip("set DEX_REAL_CODEX_MACMINI=1 on a logged-in Codex machine to run")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "node-run-called")
	oarPath := filepath.Join(dir, "oar")
	script := `#!/bin/sh
if [ "$1" = installation ]; then
  echo '[{"runtimeId":"codex","installation":{"kind":"available"},"capabilities":{"images":true,"mcpTransports":["stdio"]}}]'
  exit 0
fi
if [ "$1" = models ]; then
  echo '[{"runtimeId":"codex","models":{"kind":"ok","models":[{"id":"m","default":true,"displayName":"Model"}]}}]'
  exit 0
fi
if [ "$1" = run ]; then
  echo called >> "` + marker + `"
  exit 1
fi
echo '[]'
`
	if err := os.WriteFile(oarPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	a := coreEngine(t, Config{CLITimeout: 90 * time.Second, Home: os.Getenv("HOME"), BaseEnv: map[string]string{"PATH": os.Getenv("PATH")}})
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
	target := &CLITarget{Model: ModelRef{Provider: "test-go-codex"}, Instructions: "Be terse."}
	var first strings.Builder
	if _, failure := a.PromptCLI(t.Context(), b, CLIPrompt{Request: CLIRequest{Target: target, Text: "Reply with exactly OK"}}, CLIStream{OnText: func(delta string) { first.WriteString(delta) }}, fixtureCLIHooks(&b)); failure != "" {
		t.Fatalf("first prompt failed: %s", failure)
	}
	if strings.TrimSpace(first.String()) == "" || b.ExternalID == "" {
		t.Fatalf("first answer=%q externalID=%q", first.String(), b.ExternalID)
	}
	firstID := b.ExternalID

	b.ProcessGroup = 0
	var second strings.Builder
	if _, failure := a.PromptCLI(t.Context(), b, CLIPrompt{Request: CLIRequest{Target: target, Text: "Reply with exactly RESUMED"}}, CLIStream{OnText: func(delta string) { second.WriteString(delta) }}, fixtureCLIHooks(&b)); failure != "" {
		t.Fatalf("resume prompt failed: %s", failure)
	}
	if strings.TrimSpace(second.String()) == "" || b.ExternalID != firstID {
		t.Fatalf("resume answer=%q externalID=%q want %q", second.String(), b.ExternalID, firstID)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("Node OAR run stub was executed")
	}

	b.ProcessGroup = 0
	ctx, cancel := context.WithTimeout(t.Context(), 400*time.Millisecond)
	defer cancel()
	done := make(chan string, 1)
	go func() {
		_, failure := a.PromptCLI(ctx, b, CLIPrompt{Request: CLIRequest{Target: target, Text: "Write a very long essay about distributed systems."}}, CLIStream{}, fixtureCLIHooks(&b))
		done <- failure
	}()
	select {
	case <-done:
	case <-time.After(6 * time.Second):
		t.Fatal("canceled Go OAR prompt did not return")
	}
}

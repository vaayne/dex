package codex

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/oar/contract"
)

func TestParseRunArgs(t *testing.T) {
	spec, err := ParseRunArgs([]string{"run", "--json", "--model", "m1", "--effort", "high", "--resume", "thread-1", "--mcp-config", "/tmp/mcp.json", "--append-system-prompt-file", "/tmp/in.txt", "--image", "/tmp/a.png", "--", "codex", "hello", "world"})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Runtime != "codex" || spec.Model != "m1" || spec.Effort != "high" || spec.Resume != "thread-1" ||
		spec.MCPConfigPath != "/tmp/mcp.json" || spec.InstructionsFile != "/tmp/in.txt" ||
		len(spec.Images) != 1 || spec.Images[0] != "/tmp/a.png" || spec.Prompt != "hello world" {
		t.Fatalf("spec = %+v", spec)
	}
	for _, args := range [][]string{
		{},
		{"installation", "codex"},
		{"run", "--json", "--", "codex"},
		{"run", "--model", "m", "--", "codex", "hi"},
		{"run", "--json", "--unknown", "--", "codex", "hi"},
		{"run", "--json"},
	} {
		if _, err := ParseRunArgs(args); err == nil {
			t.Errorf("args %v accepted", args)
		}
	}
	if _, err := ParseRunArgs([]string{"run", "--json", "--model"}); err == nil {
		t.Fatal("missing flag value accepted")
	}
	if spec, err := ParseRunArgs([]string{"run", "--json", "--image", "/tmp/a.png", "--", "codex"}); err != nil || spec.Prompt != "" || len(spec.Images) != 1 {
		t.Fatalf("image-only spec = %+v %v", spec, err)
	}
}

func writeFakeCodex(t *testing.T, dir string, logPath string) {
	t.Helper()
	script := `#!/bin/sh
log="` + logPath + `"
printf 'args:%s\n' "$*" >> "$log"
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
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestCodexAppServerRunRelaysOARFramesAndResume(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "codex.log")
	writeFakeCodex(t, dir, logPath)
	t.Setenv("PATH", dir)
	instructionsPath := filepath.Join(dir, "instructions.txt")
	if err := os.WriteFile(instructionsPath, []byte("follow the rules"), 0o600); err != nil {
		t.Fatal(err)
	}
	mcpPath := filepath.Join(dir, "mcp.json")
	if err := os.WriteFile(mcpPath, []byte(`[{"name":"dex","command":"dex-mcp","args":["--stdio"],"env":{"TOKEN":"x"}}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		resume string
	}{
		{"start", ""},
		{"resume", "thread-go-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			spec := RunSpec{Runtime: "codex", Model: "m1", Effort: "high", Resume: tc.resume,
				MCPConfigPath: mcpPath, InstructionsFile: instructionsPath, Prompt: "say hi"}
			run, err := StartCodexAppServer(t.Context(), spec, dir, os.Environ(), &out)
			if err != nil {
				t.Fatal(err)
			}
			result := run.Wait(t.Context())
			if result.Err != nil || result.ExitCode != 0 {
				t.Fatalf("result = %+v", result)
			}
			WriteCodexOutcome(&out, result.Err, result.Stderr)
			lines := strings.Split(strings.TrimSpace(out.String()), "\n")
			var sawOpen, sawDelta, sawEnd, sawOutcome bool
			for _, line := range lines {
				var row struct {
					Kind      string `json:"kind"`
					SessionID string `json:"sessionId"`
					Body      struct {
						Type   string               `json:"type"`
						Events []contract.EventBody `json:"events"`
					} `json:"body"`
					Outcome *struct {
						Kind string `json:"kind"`
					} `json:"outcome"`
				}
				if err := json.Unmarshal([]byte(line), &row); err != nil {
					t.Fatalf("bad line %q: %v", line, err)
				}
				if row.Outcome != nil {
					sawOutcome = row.Outcome.Kind == "completed"
					continue
				}
				if row.Kind != "frame" || row.SessionID != "thread-go-1" {
					t.Fatalf("frame row = %s", line)
				}
				if row.Body.Type == "thread/opened" {
					sawOpen = true
				}
				for _, event := range row.Body.Events {
					if event.Kind == "text_delta" && event.Text == "gocodex reply" {
						sawDelta = true
					}
					if event.Kind == "turn_ended" && strings.Contains(string(event.Outcome), `"completed"`) {
						sawEnd = true
					}
				}
			}
			if !sawOpen || !sawDelta || !sawEnd || !sawOutcome {
				t.Fatalf("frames missing: open=%v delta=%v end=%v outcome=%v\n%s", sawOpen, sawDelta, sawEnd, sawOutcome, out.String())
			}
		})
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	if !strings.Contains(log, "args:app-server -c sandbox_mode=\"danger-full-access\" --listen stdio://") {
		t.Fatalf("codex launched with wrong args: %s", log)
	}
	for _, want := range []string{
		`thread/start:{`,
		`"model":"m1"`, `"model_reasoning_effort":"high"`, `"developerInstructions":"follow the rules"`,
		`"mcp_servers":{"dex":{"args":["--stdio"],"command":"dex-mcp","enabled":true,"env":{"TOKEN":"x"}}}`,
		`thread/resume:{`, `"threadId":"thread-go-1"`, `"excludeTurns":true`,
		`turn/start:{`, `"input":[{"text":"say hi","type":"text"}]`,
	} {
		if !strings.Contains(log, want) {
			t.Errorf("codex request log missing %q\n%s", want, log)
		}
	}
}

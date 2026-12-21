package codex

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/oar/cli"
)

func startCLI(ctx context.Context, spec cli.Spec) (*cli.Process, error) {
	return cli.Start(ctx, spec, CLIHandler{})
}

func writeCodexProbeScript(t *testing.T, dir, body string) string {
	t.Helper()
	script := `#!/bin/sh
case "$*" in
  "--version") echo "codex-cli 0.179.0"; exit 0;;
  "app-server --help") echo "Usage: codex app-server [OPTIONS]"; exit 0;;
  "login status") echo "Logged in using ChatGPT"; exit 0;;
esac
while IFS= read -r line; do
  case "$line" in
` + body + `
  esac
done
`
	path := filepath.Join(dir, "codex")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func runVirtualOAR(t *testing.T, dir string, args ...string) (string, cli.Result) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	proc, err := startCLI(ctx, cli.Spec{
		Program: "oar", Args: args, CWD: dir,
		Env: []string{"PATH=" + dir, "HOME=" + dir},
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(proc.Stdout)
	if err != nil {
		t.Fatal(err)
	}
	return string(out), proc.Stop(true)
}

func TestInstallationAndAuthProbe(t *testing.T) {
	t.Parallel()
	dir := writeCodexProbeScript(t, t.TempDir(), "")
	out, result := runVirtualOAR(t, dir, "installation", "--json")
	if result.ExitCode != 0 || !strings.Contains(out, `"runtimeId":"codex"`) || !strings.Contains(out, `"kind":"available"`) || !strings.Contains(out, `"version":"0.179.0"`) {
		t.Fatalf("installation: %+v %s", result, out)
	}
	out, result = runVirtualOAR(t, dir, "account", "status", "--json")
	if result.ExitCode != 0 || !strings.Contains(out, `"status":{"kind":"logged_in"}`) {
		t.Fatalf("account status: %+v %s", result, out)
	}
	if _, err := startCLI(t.Context(), cli.Spec{Program: "oar", Args: []string{"models", "agy"}, CWD: dir, Env: []string{"PATH=" + dir}}); err == nil {
		t.Fatal("non-codex runtime was accepted")
	}
}

func TestModelsAndQuotaProbe(t *testing.T) {
	t.Parallel()
	modelsDir := writeCodexProbeScript(t, t.TempDir(), `
    *'"method":"initialize"'*) echo '{"id":1,"result":{}}';;
    *'"method":"model/list"'*) echo '{"id":2,"result":{"data":[{"model":"m","displayName":"Model","isDefault":true,"supportedReasoningEfforts":[{"reasoningEffort":"high"}]}],"nextCursor":""}}';;
    *'"method":"config/read"'*) echo '{"id":3,"result":{"config":{"model":"m"}}}';;
`)
	out, result := runVirtualOAR(t, modelsDir, "models", "codex", "--cwd", modelsDir, "--timeout", "15000", "--json")
	if result.ExitCode != 0 || !strings.Contains(out, `"models":{"kind":"ok"`) {
		t.Fatalf("models: %+v %s", result, out)
	}
	var models []struct {
		RuntimeID string `json:"runtimeId"`
		Models    struct {
			Kind string `json:"kind"`
			List []struct {
				ID           string   `json:"id"`
				DisplayName  string   `json:"displayName"`
				Default      bool     `json:"default"`
				EffortLevels []string `json:"effortLevels"`
			} `json:"models"`
		} `json:"models"`
	}
	if err := json.Unmarshal([]byte(out), &models); err != nil || len(models) != 1 || len(models[0].Models.List) != 1 || !models[0].Models.List[0].Default ||
		models[0].Models.List[0].ID != "m" || !containsString(models[0].Models.List[0].EffortLevels, "high") {
		t.Fatalf("models output = %s (%v)", out, err)
	}

	quotaDir := writeCodexProbeScript(t, t.TempDir(), `
    *'"method":"initialize"'*) echo '{"id":1,"result":{}}';;
    *'"method":"account/read"'*) echo '{"id":2,"result":{"account":{"type":"chatgpt","email":"user@example.test"},"requiresOpenaiAuth":true}}';;
    *'"method":"account/rateLimits/read"'*) echo '{"id":3,"result":{"rateLimits":{"limitId":"codex","planType":"Pro","primary":{"usedPercent":25,"windowDurationMins":1440,"resetsAt":1767225600}}}}';;
`)
	out, result = runVirtualOAR(t, quotaDir, "account", "usage", "codex", "--json")
	if result.ExitCode != 0 || !strings.Contains(out, `"kind":"available"`) || !strings.Contains(out, `"plan":"Pro"`) || !strings.Contains(out, `"label":"Codex · 1 day"`) {
		t.Fatalf("quota: %+v %s", result, out)
	}
}

func containsString(items []string, want string) bool {
	return slices.Contains(items, want)
}

func TestCodexLoginProbeEmitsDeviceCodeAndResult(t *testing.T) {
	t.Parallel()
	dir := writeCodexProbeScript(t, t.TempDir(), `
    *'"method":"initialize"'*) echo '{"id":1,"result":{}}';;
    *'"method":"account/login/start"'*)
      echo '{"id":2,"result":{"loginId":"l1","verificationUrl":"https://example.test/device","userCode":"A1-B2"}}'
      (sleep 0.1; echo '{"method":"account/login/completed","params":{"loginId":"l1","success":true}}') &
      ;;
    *'"method":"account/read"'*) echo '{"id":3,"result":{"account":{"type":"chatgpt"}}}';;
`)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	proc, err := startCLI(ctx, cli.Spec{Program: "oar", Args: []string{"account", "login", "codex", "--json"}, CWD: dir, Env: []string{"PATH=" + dir, "HOME=" + dir}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(proc.Stdout)
	if err != nil {
		t.Fatal(err)
	}
	result := proc.Stop(true)
	if result.ExitCode != 0 || !strings.Contains(string(out), `"verificationUri":"https://example.test/device"`) ||
		!strings.Contains(string(out), `"userCode":"A1-B2"`) || !strings.Contains(string(out), `"kind":"logged_in"`) {
		t.Fatalf("login: %+v %s", result, out)
	}
}

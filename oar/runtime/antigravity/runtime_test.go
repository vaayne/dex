package antigravity

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/testutil/fakeagy"
	"github.com/vaayne/dex/oar/cli"
)

func runVirtual(t *testing.T, spec cli.Spec, args ...string) (string, cli.Result) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	proc, err := StartCLIForTest(ctx, spec, args...)
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(proc.Stdout)
	if err != nil {
		t.Fatal(err)
	}
	return string(out), proc.Stop(true)
}

// StartCLIForTest uses the runtime handler directly, matching cli.Start's
// handler contract for tests in this package.
func StartCLIForTest(ctx context.Context, spec cli.Spec, args ...string) (*cli.Process, error) {
	spec.Args = args
	return cli.Start(ctx, spec, CLIHandler{})
}

func TestUserDiscoversAntigravityInstallationAndStatus(t *testing.T) {
	t.Parallel()
	bin := writeFakeAgy(t, &fakeagy.Behavior{LoggedOut: true})
	spec := cli.Spec{Program: "oar", CWD: t.TempDir(), Env: fakeAgyEnv(bin, t.TempDir())}
	out, result := runVirtual(t, spec, "installation", "--json")
	if result.ExitCode != 0 {
		t.Fatalf("installation result = %+v; output=%s", result, out)
	}
	var install []struct {
		RuntimeID    string `json:"runtimeId"`
		Installation struct {
			Kind    string `json:"kind"`
			Command string `json:"command"`
			Version string `json:"version"`
		} `json:"installation"`
		Capabilities struct {
			Images        bool     `json:"images"`
			MCPTransports []string `json:"mcpTransports"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal([]byte(out), &install); err != nil || len(install) != 1 || install[0].RuntimeID != "antigravity" ||
		install[0].Installation.Kind != "available" || install[0].Installation.Version != "1.6.0" ||
		install[0].Installation.Command != filepath.Join(bin, "agy") || !install[0].Capabilities.Images ||
		!slices.Equal(install[0].Capabilities.MCPTransports, []string{"stdio", "http"}) {
		t.Fatalf("installation = %+v (%v)", install, err)
	}
	out, result = runVirtual(t, spec, "account", "status", "--json")
	if result.ExitCode != 0 || !strings.Contains(out, `"status":{"kind":"logged_out"}`) {
		t.Fatalf("status = %+v; output=%s", result, out)
	}
	out, result = runVirtual(t, spec, "account", "usage", "--json")
	if result.ExitCode != 0 || !strings.Contains(out, `"kind":"reauth_required"`) {
		t.Fatalf("usage signed out = %+v; output=%s", result, out)
	}

	// Signed in: status succeeds and usage projects the native model groups.
	signedIn := writeFakeAgy(t, &fakeagy.Behavior{})
	spec.Env = fakeAgyEnv(signedIn, t.TempDir())
	out, result = runVirtual(t, spec, "account", "status", "--json")
	if result.ExitCode != 0 || !strings.Contains(out, `"status":{"kind":"logged_in"}`) {
		t.Fatalf("signed in status = %+v; output=%s", result, out)
	}
	out, result = runVirtual(t, spec, "account", "usage", "--json")
	if result.ExitCode != 0 || !strings.Contains(out, `"kind":"available"`) ||
		!strings.Contains(out, `"label":"Gemini Models · Weekly Limit"`) ||
		!strings.Contains(out, `"usedRatio":0.25`) {
		t.Fatalf("usage signed in = %+v; output=%s", result, out)
	}
	// Installing an available runtime is a no-op.
	out, result = runVirtual(t, spec, "install", "antigravity", "--json")
	if result.ExitCode != 0 || !strings.Contains(out, `"kind":"already_installed"`) {
		t.Fatalf("install = %+v; output=%s", result, out)
	}
}

func TestUserListsAntigravityModelsAndEfforts(t *testing.T) {
	t.Parallel()
	logPath := filepath.Join(t.TempDir(), "requests.jsonl")
	bin := writeFakeAgy(t, &fakeagy.Behavior{
		RequestLogFile: logPath,
		Models:         []string{"model-a", "model-b"},
		ModelEfforts: map[string][]string{
			"model-a": {"low", "medium", "high"},
			"model-b": {"low", "high"},
		},
	})
	spec := cli.Spec{Program: "oar", CWD: t.TempDir(), Env: fakeAgyEnv(bin, t.TempDir())}
	out, result := runVirtual(t, spec, "models", "antigravity", "--cwd", spec.CWD, "--timeout", "15000", "--json")
	if result.ExitCode != 0 || !strings.Contains(out, `"kind":"ok"`) {
		t.Fatalf("models = %+v; output=%s", result, out)
	}
	type row struct {
		Models struct {
			Kind   string `json:"kind"`
			Models []struct {
				ID            string   `json:"id"`
				DisplayName   string   `json:"displayName"`
				Default       bool     `json:"default"`
				EffortLevels  []string `json:"effortLevels"`
				DefaultEffort string   `json:"defaultEffort"`
			} `json:"models"`
		} `json:"models"`
	}
	var rows []row
	if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != 1 || rows[0].Models.Kind != "ok" || len(rows[0].Models.Models) != 2 {
		t.Fatalf("models rows = %+v (%v); output=%s", rows, err, out)
	}
	models := rows[0].Models.Models
	if models[0].ID != "model-a" || !models[0].Default || !slices.Equal(models[0].EffortLevels, []string{"low", "medium", "high"}) ||
		models[1].ID != "model-b" || !slices.Equal(models[1].EffortLevels, []string{"low", "high"}) {
		t.Fatalf("models = %+v", models)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	for _, want := range []string{`"method":"initialize"`, `"method":"session/new"`, `"method":"session/set_config_option"`, `"method":"session/close"`} {
		if !strings.Contains(log, want) {
			t.Errorf("request log missing %s: %s", want, log)
		}
	}
	if strings.Contains(log, `"method":"session/prompt"`) {
		t.Fatalf("model listing prompted a turn: %s", log)
	}
	requests := requestLog(t, logPath)
	selected := map[string]bool{}
	for _, request := range requests {
		if request["method"] != "session/set_config_option" {
			continue
		}
		params, _ := request["params"].(map[string]any)
		if params["configId"] == "model" {
			selected[params["value"].(string)] = true
		}
	}
	if !selected["model-a"] || !selected["model-b"] {
		t.Fatalf("model listing did not read and restore model menus: %v", selected)
	}
}

func writeRunInputs(t *testing.T) (dir, instructions, mcpConfig, image string) {
	t.Helper()
	dir = t.TempDir()
	instructions = filepath.Join(dir, "instructions.txt")
	if err := os.WriteFile(instructions, []byte("bot instructions"), 0o600); err != nil {
		t.Fatal(err)
	}
	mcpConfig = filepath.Join(dir, "mcp.json")
	data, err := json.Marshal([]map[string]any{{
		"name": "dex", "command": "dex", "args": []string{"mcp"}, "env": map[string]string{},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mcpConfig, data, 0o600); err != nil {
		t.Fatal(err)
	}
	image = filepath.Join(dir, "image.png")
	if err := os.WriteFile(image, []byte("png-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, instructions, mcpConfig, image
}

func requestLog(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		var row map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		out = append(out, row)
	}
	return out
}

func TestUserRunsAntigravityPromptWithImagesInstructionsAndResume(t *testing.T) {
	t.Parallel()
	logPath := filepath.Join(t.TempDir(), "requests.jsonl")
	bin := writeFakeAgy(t, &fakeagy.Behavior{RequestLogFile: logPath})
	project, instructions, mcpConfig, image := writeRunInputs(t)
	spec := cli.Spec{Program: "oar", CWD: project, Env: fakeAgyEnv(bin, t.TempDir())}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	proc, err := StartCLIForTest(ctx, spec,
		"run", "--json", "--model", "model-b-high",
		"--mcp-config", mcpConfig, "--append-system-prompt-file", instructions,
		"--image", image, "--", "antigravity", "hello tool")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(proc.Stdout)
	if err != nil {
		t.Fatal(err)
	}
	result := proc.Stop(true)
	out := string(raw)
	if result.ExitCode != 0 || !strings.Contains(out, `"outcome":{"kind":"completed"}`) ||
		!strings.Contains(out, `"text":"agy reply: hello tool [1 image]"`) ||
		!strings.Contains(out, `"type":"tool_call_update"`) || !strings.Contains(out, `"kind":"usage"`) {
		t.Fatalf("run = %+v; output=%s", result, out)
	}
	if !strings.Contains(out, `"sessionId":"agy-session-1"`) {
		t.Fatalf("run output has no session id: %s", out)
	}
	requests := requestLog(t, logPath)
	for _, request := range requests {
		method, _ := request["method"].(string)
		params, _ := request["params"].(map[string]any)
		switch method {
		case "session/new":
			if params["cwd"] != project {
				t.Fatalf("session/new cwd = %v, want %q", params["cwd"], project)
			}
			servers, _ := params["mcpServers"].([]any)
			if len(servers) != 1 {
				t.Fatalf("session/new mcpServers = %v", params["mcpServers"])
			}
			meta, _ := params["_meta"].(map[string]any)
			native, _ := meta["antigravity"].(map[string]any)
			systemPrompt, _ := native["systemPrompt"].(map[string]any)
			if systemPrompt["append"] != "bot instructions" {
				t.Fatalf("session/new meta = %v", params["_meta"])
			}
		case "session/prompt":
			blocks, _ := params["prompt"].([]any)
			if len(blocks) != 2 {
				t.Fatalf("prompt blocks = %v", params["prompt"])
			}
			imageBlock, _ := blocks[0].(map[string]any)
			if imageBlock["type"] != "image" || imageBlock["mimeType"] != "image/png" ||
				imageBlock["data"] != base64.StdEncoding.EncodeToString([]byte("png-data")) {
				t.Fatalf("image block = %v", imageBlock)
			}
			textBlock, _ := blocks[1].(map[string]any)
			if textBlock["type"] != "text" || textBlock["text"] != "hello tool" {
				t.Fatalf("text block = %v", textBlock)
			}
		}
	}
	methods := make([]string, 0, len(requests))
	for _, request := range requests {
		methods = append(methods, request["method"].(string))
	}
	if !slices.Contains(methods, "session/set_config_option") || !slices.Contains(methods, "session/close") {
		t.Fatalf("methods = %v", methods)
	}

	// Resume uses the saved native session without opening a new one.
	before := len(requests)
	proc, err = StartCLIForTest(ctx, spec, "run", "--json", "--resume", "agy-session-1", "--", "antigravity", "second")
	if err != nil {
		t.Fatal(err)
	}
	raw, err = io.ReadAll(proc.Stdout)
	if err != nil {
		t.Fatal(err)
	}
	result = proc.Stop(true)
	if result.ExitCode != 0 || !strings.Contains(string(raw), "agy reply: second") {
		t.Fatalf("resume = %+v; output=%s", result, raw)
	}
	requests = requestLog(t, logPath)[before:]
	methods = methods[:0]
	for _, request := range requests {
		methods = append(methods, request["method"].(string))
	}
	if !slices.Contains(methods, "session/list") || !slices.Contains(methods, "session/resume") || slices.Contains(methods, "session/new") {
		t.Fatalf("resume methods = %v", methods)
	}
}

func TestUserRefusesAntigravityResumeInAnotherDirectory(t *testing.T) {
	t.Parallel()
	bin := writeFakeAgy(t, &fakeagy.Behavior{SavedCwd: "/somewhere/else"})
	spec := cli.Spec{Program: "oar", CWD: t.TempDir(), Env: fakeAgyEnv(bin, t.TempDir())}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	proc, err := StartCLIForTest(ctx, spec, "run", "--json", "--resume", "agy-session-1", "--", "antigravity", "hello")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(proc.Stdout)
	if err != nil {
		t.Fatal(err)
	}
	result := proc.Stop(true)
	if result.ExitCode != 1 || len(raw) != 0 ||
		!strings.HasPrefix(result.Stderr, "antigravity session did not open: ") ||
		!strings.Contains(result.Stderr, "lives in /somewhere/else") {
		t.Fatalf("resume refusal = %+v; stdout=%s", result, raw)
	}
}

func TestUserSeesAntigravityQuotaNoticeOutcome(t *testing.T) {
	t.Parallel()
	bin := writeFakeAgy(t, &fakeagy.Behavior{QuotaNotice: true})
	spec := cli.Spec{Program: "oar", CWD: t.TempDir(), Env: fakeAgyEnv(bin, t.TempDir())}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	proc, err := StartCLIForTest(ctx, spec, "run", "--json", "--", "antigravity", "hello")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(proc.Stdout)
	if err != nil {
		t.Fatal(err)
	}
	result := proc.Stop(true)
	out := string(raw)
	if result.ExitCode != 1 || !strings.Contains(out, `"kind":"failed"`) || !strings.Contains(out, `"failure":"quota"`) || !strings.Contains(out, `"resetsAt"`) {
		t.Fatalf("quota outcome = %+v; output=%s", result, out)
	}
}

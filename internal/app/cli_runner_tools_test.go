package app_test

import (
	"bytes"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestUserCallsRunnerToolsFromCLI(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	const secretValue = "runner-secret-value-42"
	d.must(t, http.MethodPut, "/api/bots/default/vault", map[string]string{
		"scope": "agent", "name": "RUNNER_SECRET", "value": secretValue,
	}, nil)
	if status, body := d.reload(t); status != http.StatusOK {
		t.Fatalf("reload: %d %s", status, body)
	}
	registerCLIProvider(t, d)

	workdir := t.TempDir()
	workspace := filepath.Join(dir, "agents", "default", "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	release := holdCLIMCP(t, workdir)
	id := newMachineCLISession(t, d, "", workdir)
	turn := d.send(t, id, "Use runner tools")
	client := connectCLIMCP(t, awaitCLIMCP(t, workdir))
	setup := cliSystemPrompt(t, workdir)
	if strings.Contains(setup, "Your working directory is on Runner") || !strings.Contains(setup, "You work on Runner local.") || !strings.Contains(setup, "runner_read") {
		t.Fatalf("CLI prompt missing runner guidance: %q", setup)
	}

	// All four tools are direct tools of the Dex server, and runner_read is read-only.
	listed := map[string]bool{}
	tools, err := client.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		listed[tool.Name] = tool.Annotations != nil && tool.Annotations.ReadOnlyHint
	}
	for name, readOnly := range map[string]bool{"runner_read": true, "runner_write": false, "runner_edit": false, "runner_bash": false} {
		if got, ok := listed[name]; !ok || got != readOnly {
			t.Fatalf("tools/list %s: listed=%v readOnly=%v, want readOnly=%v", name, ok, got, readOnly)
		}
	}
	if !strings.Contains(setup, "Relative paths then start in that Runner's Bot workspace.") ||
		!strings.Contains(setup, "In Connected CLI, call these four Runner tools directly without tool_search.") {
		t.Fatalf("CLI prompt missing path or direct call guidance: %q", setup)
	}

	// A direct call and a call_tool call both work, and they are searchable.
	if got := cliMCPText(t, callCLIMeta(t, client, "runner_bash", map[string]any{"runnerId": "local", "command": "pwd"})); !strings.Contains(got, workspace) {
		t.Fatalf("direct runner_bash did not run in the Bot workspace: %q", got)
	}
	searched := callCLIMeta(t, client, "tool_search", map[string]any{"query": "runner_read"})
	found := false
	for _, block := range searched.Content {
		if text, ok := block.(*mcp.TextContent); ok && strings.HasPrefix(text.Text, "runner_read [read-only]\n") {
			found = true
		}
	}
	if searched.IsError || !found {
		t.Fatalf("tool_search(runner_read)=%v", searched)
	}
	if got := requireCLIToolText(t, client, "runner_bash", map[string]any{"runnerId": "local", "command": "echo via-call-tool"}); !strings.Contains(got, "via-call-tool") {
		t.Fatalf("call_tool runner_bash=%q", got)
	}

	// Write, read, and edit a file with a relative path, which starts in the Bot workspace.
	if got := requireCLIDirectText(t, client, "runner_write", map[string]any{
		"runnerId": "local", "path": "notes/hello.txt", "content": "hello world\n",
	}); !strings.Contains(got, "notes/hello.txt") {
		t.Fatalf("runner_write=%q", got)
	}
	if got := requireCLIDirectText(t, client, "runner_read", map[string]any{
		"runnerId": "local", "path": "notes/hello.txt",
	}); !strings.Contains(got, "hello world") {
		t.Fatalf("runner_read=%q", got)
	}
	if got := requireCLIDirectText(t, client, "runner_edit", map[string]any{
		"runnerId": "local",
		"path":     "notes/hello.txt",
		"edits":    []map[string]any{{"oldText": "world", "newText": "runner"}},
	}); !strings.Contains(got, "notes/hello.txt") {
		t.Fatalf("runner_edit=%q", got)
	}
	if got := requireCLIDirectText(t, client, "runner_read", map[string]any{
		"runnerId": "local", "path": "notes/hello.txt",
	}); !strings.Contains(got, "hello runner") {
		t.Fatalf("runner_read after edit=%q", got)
	}

	// Run a bash command with vault env injection and verify output masking.
	if got := requireCLIDirectText(t, client, "runner_bash", map[string]any{
		"runnerId": "local",
		"command":  `printf '%s:%s' "$(cat notes/hello.txt)" "$TOKEN"`,
		"env":      map[string]string{"TOKEN": "vault:RUNNER_SECRET"},
	}); !strings.Contains(got, "hello runner:[vault:RUNNER_SECRET]") || strings.Contains(got, secretValue) {
		t.Fatalf("runner_bash=%q", got)
	}

	// Large bash output uses the same tail window and spill diagnostic as native bash.
	if got := requireCLIDirectText(t, client, "runner_bash", map[string]any{
		"runnerId": "local", "command": "seq 1 3000",
	}); !strings.Contains(got, "3000") || strings.HasPrefix(got, "1\n") || !strings.Contains(got, "Full output: ") {
		t.Fatalf("runner_bash did not retain tail with spill path: len=%d", len(got))
	}

	// Non-zero exit returns an error with both output and exit code.
	failed := callCLIMeta(t, client, "runner_bash", map[string]any{
		"runnerId": "local", "command": "printf 'boom\\n'; exit 7",
	})
	if text := cliDirectText(t, "runner_bash", failed); !failed.IsError || !strings.Contains(text, "boom") || !strings.Contains(text, "7") {
		t.Fatalf("runner_bash failure: isError=%v text=%q", failed.IsError, text)
	}

	// The relative path landed in the Bot workspace, not in the Session workdir.
	if _, err := os.Stat(filepath.Join(workspace, "notes", "hello.txt")); err != nil {
		t.Fatalf("file missing from the Bot workspace: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workdir, "notes", "hello.txt")); !os.IsNotExist(err) {
		t.Fatalf("relative write reached the Session workdir: %v", err)
	}

	// An image file returns MCP image content.
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "dot.png"), img.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	picture := callCLIMeta(t, client, "runner_read", map[string]any{"runnerId": "local", "path": "dot.png"})
	hasImage := false
	for _, block := range picture.Content {
		if image, ok := block.(*mcp.ImageContent); ok && image.MIMEType == "image/png" && len(image.Data) > 0 {
			hasImage = true
		}
	}
	if picture.IsError || !hasImage {
		t.Fatalf("runner_read of a PNG did not return image content: %v", picture)
	}

	// Unknown runnerId returns an error.
	missing := callCLIMeta(t, client, "runner_read", map[string]any{
		"runnerId": "no-such-runner", "path": "notes/hello.txt",
	})
	if !missing.IsError {
		t.Fatalf("expected unknown runnerId to fail, got %q", cliMCPText(t, missing))
	}

	finishCLIMCP(t, release, d, turn)
}

// cliDirectText joins the text blocks of a direct tool result. A tool can add
// diagnostics, such as the spill path or the exit code, as extra blocks.
func cliDirectText(t *testing.T, name string, result *mcp.CallToolResult) string {
	t.Helper()
	var parts []string
	for _, block := range result.Content {
		text, ok := block.(*mcp.TextContent)
		if !ok {
			t.Fatalf("%s: unexpected block %T", name, block)
		}
		parts = append(parts, text.Text)
	}
	return strings.Join(parts, "\n")
}

func requireCLIDirectText(t *testing.T, client *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	result := callCLIMeta(t, client, name, args)
	text := cliDirectText(t, name, result)
	if result.IsError {
		t.Fatalf("%s: %s", name, text)
	}
	return text
}

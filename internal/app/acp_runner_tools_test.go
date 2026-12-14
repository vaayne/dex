package app_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestUserCallsRunnerToolsFromAcp(t *testing.T) {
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
	registerAcpProvider(t, d)

	project := t.TempDir()
	release := holdAcpMCP(t, project)
	id := newMachineACPSession(t, d, "", project)
	turn := d.send(t, id, "Use runner tools")
	client := connectAcpMCP(t, awaitAcpMCP(t, project, "resume"))
	setup := waitTaskFile(t, filepath.Join(project, "acp-mcp-resume"))
	if !strings.Contains(setup, "Current runner: local.") || !strings.Contains(setup, "runner_read") {
		t.Fatalf("ACP prompt missing runner guidance: %q", setup)
	}

	// All four tools are discoverable via tool_search, and runner_read is marked read-only.
	for name, readOnly := range map[string]bool{
		"runner_read":  true,
		"runner_write": false,
		"runner_edit":  false,
		"runner_bash":  false,
	} {
		result := callAcpMeta(t, client, "tool_search", map[string]any{"query": name})
		found := false
		for _, block := range result.Content {
			text, ok := block.(*mcp.TextContent)
			if !ok {
				continue
			}
			prefix := name + "\n"
			if readOnly {
				prefix = name + " [read-only]\n"
			}
			if strings.HasPrefix(text.Text, prefix) {
				found = true
				break
			}
		}
		if result.IsError || !found {
			t.Fatalf("tool_search(%s) did not return expected entry (readOnly=%v)", name, readOnly)
		}
	}

	// Write, read, and edit a file on the local Runner's bot workspace.
	if got := requireAcpToolText(t, client, "runner_write", map[string]any{
		"runnerId": "local", "path": "notes/hello.txt", "content": "hello world\n",
	}); !strings.Contains(got, "notes/hello.txt") {
		t.Fatalf("runner_write=%q", got)
	}
	if got := requireAcpToolText(t, client, "runner_read", map[string]any{
		"runnerId": "local", "path": "notes/hello.txt",
	}); !strings.Contains(got, "hello world") {
		t.Fatalf("runner_read=%q", got)
	}
	if got := requireAcpToolText(t, client, "runner_edit", map[string]any{
		"runnerId": "local",
		"path":     "notes/hello.txt",
		"edits":    []map[string]any{{"oldText": "world", "newText": "runner"}},
	}); !strings.Contains(got, "notes/hello.txt") {
		t.Fatalf("runner_edit=%q", got)
	}
	if got := requireAcpToolText(t, client, "runner_read", map[string]any{
		"runnerId": "local", "path": "notes/hello.txt",
	}); !strings.Contains(got, "hello runner") {
		t.Fatalf("runner_read after edit=%q", got)
	}

	// Run a bash command with vault env injection and verify output masking.
	if got := requireAcpToolText(t, client, "runner_bash", map[string]any{
		"runnerId": "local",
		"command":  `printf '%s:%s' "$(cat notes/hello.txt)" "$TOKEN"`,
		"env":      map[string]string{"TOKEN": "vault:RUNNER_SECRET"},
	}); !strings.Contains(got, "hello runner:[vault:RUNNER_SECRET]") || strings.Contains(got, secretValue) {
		t.Fatalf("runner_bash=%q", got)
	}

	// Large bash output uses the same tail window and spill diagnostic as native bash.
	if got := requireAcpToolText(t, client, "runner_bash", map[string]any{
		"runnerId": "local", "command": "seq 1 3000",
	}); !strings.Contains(got, "3000") || strings.HasPrefix(got, "1\n") || !strings.Contains(got, "Full output: ") {
		t.Fatalf("runner_bash did not retain tail with spill path: len=%d", len(got))
	}

	// Non-zero exit returns an error with both output and exit code.
	failed := callAcpTool(t, client, "runner_bash", map[string]any{
		"runnerId": "local", "command": "printf 'boom\\n'; exit 7",
	})
	if text := acpMCPText(t, failed); !failed.IsError || !strings.Contains(text, "boom") || !strings.Contains(text, "7") {
		t.Fatalf("runner_bash failure: isError=%v text=%q", failed.IsError, text)
	}

	// Binary files are rejected by ACP runner_read.
	workspace := filepath.Join(dir, "agents", "default", "workspace")
	if err := os.WriteFile(filepath.Join(workspace, "binary.dat"), []byte{0x00, 0xff, 0x01}, 0o600); err != nil {
		t.Fatal(err)
	}
	binResult := callAcpTool(t, client, "runner_read", map[string]any{
		"runnerId": "local", "path": "binary.dat",
	})
	if !binResult.IsError {
		t.Fatalf("expected binary runner_read to fail, got %q", acpMCPText(t, binResult))
	}

	// Unknown runnerId returns an error.
	missing := callAcpTool(t, client, "runner_read", map[string]any{
		"runnerId": "no-such-runner", "path": "notes/hello.txt",
	})
	if !missing.IsError {
		t.Fatalf("expected unknown runnerId to fail, got %q", acpMCPText(t, missing))
	}

	finishAcpMCP(t, release, d, turn)
}

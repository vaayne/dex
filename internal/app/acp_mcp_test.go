package app_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/recally-io/dex/internal/api"
)

func TestUserReadsTasksThroughAcpWithOneTurnGrants(t *testing.T) {
	t.Parallel()
	// Given a local ACP CLI and a Task visible to its Session.
	d := startDex(t, t.TempDir(), "")
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"assigneeBotId": "default", "title": "ACP task fixture"}, &task, http.StatusCreated)
	registerAcpProvider(t, d)
	project := t.TempDir()
	release := holdAcpMCP(t, project)
	id := newMachineACPSession(t, d, "", project)

	// When the CLI opens and resumes its first session, both requests advertise the same grant.
	first := d.send(t, id, "first")
	opened := awaitAcpMCP(t, project, "new")
	active := awaitAcpMCP(t, project, "resume")
	if opened.Token != active.Token || opened.URL != active.URL {
		t.Fatal("new and resume did not advertise the same turn grant")
	}
	client := connectAcpMCP(t, active)
	list, err := client.ListTools(t.Context(), nil)
	if err != nil || len(list.Tools) != 1 || list.Tools[0].Name != "task_read" {
		t.Fatalf("expected only task_read: %v, %v", list, err)
	}
	// Then validated calls read the Task. Invalid arguments return MCP tool errors.
	for _, args := range []map[string]any{{}, {"id": task.Key, "afterSeq": -1}, {"id": task.Key, "extra": true}} {
		if result := callAcpTask(t, client, args); !result.IsError {
			t.Fatalf("invalid arguments succeeded: %v", args)
		}
	}
	assertAcpTask(t, client, task)
	active.requireStatus(t, d.srv.URL+"/api/tasks", http.MethodGet, http.StatusUnauthorized)
	finishAcpMCP(t, release, d, first)
	active.requireStatus(t, active.URL, http.MethodPost, http.StatusUnauthorized)

	// When the same CLI session resumes again, only its new grant works.
	if err := os.Remove(filepath.Join(project, "acp-mcp-resume")); err != nil {
		t.Fatal(err)
	}
	second := d.send(t, id, "second")
	next := awaitAcpMCP(t, project, "resume")
	if next.Token == active.Token || next.SessionID != active.SessionID {
		t.Fatal("resume must keep the CLI session and replace its grant")
	}
	active.requireStatus(t, active.URL, http.MethodPost, http.StatusUnauthorized)
	assertAcpTask(t, connectAcpMCP(t, next), task)
	finishAcpMCP(t, release, d, second)
}

func TestUserGetsVaultMaskedAcpResults(t *testing.T) {
	t.Parallel()
	// Given a Task with text that contains a value in this Bot's Vault.
	d := startDex(t, t.TempDir(), "")
	const value = "acp-vault-test-fixture"
	d.must(t, http.MethodPut, "/api/bots/default/vault", map[string]string{
		"scope": "agent", "name": "ACP_TEST", "value": value,
	}, nil)
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"assigneeBotId": "default", "title": "Fixture " + value}, &task, http.StatusCreated)
	registerAcpProvider(t, d)
	project := t.TempDir()
	release := holdAcpMCP(t, project)
	id := newMachineACPSession(t, d, "", project)

	// When the CLI reads the Task, Dex masks the value before returning the text.
	turn := d.send(t, id, "Read the fixture")
	client := connectAcpMCP(t, awaitAcpMCP(t, project, "resume"))
	result := callAcpTask(t, client, map[string]any{"id": task.Key})
	text := acpMCPText(t, result)
	if result.IsError || strings.Contains(text, value) || !strings.Contains(text, "Fixture [vault:ACP_TEST]") {
		t.Fatalf("expected a masked Task result: %s", text)
	}
	finishAcpMCP(t, release, d, turn)
}

func TestUserApprovesOneAcpTaskRead(t *testing.T) {
	t.Parallel()
	// Given an ACP Session whose Task policy asks the Owner.
	d := startDex(t, t.TempDir(), "")
	manifest := strings.Replace(guardManifest, `["notes_file","bash"]`, `["task_read"]`, 1)
	in := api.PluginPackageInput{Package: new(zipForPluginTest(t, manifest, guardScript, false))}
	var preview struct {
		Digest      string         `json:"digest"`
		Permissions jsontext.Value `json:"permissions"`
	}
	d.must(t, http.MethodPost, pluginSettings+"/inspect", in, &preview)
	d.must(t, http.MethodPost, pluginSettings, api.InstallPluginJSONBody{Package: in.Package, Digest: preview.Digest, Permissions: preview.Permissions}, nil)
	d.must(t, http.MethodPut, pluginSettings+"/guard/enabled", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"assigneeBotId": "default", "title": "Approval fixture"}, &task, http.StatusCreated)
	registerAcpProvider(t, d)
	project := t.TempDir()
	release := holdAcpMCP(t, project)
	id := newMachineACPSession(t, d, "", project)
	args := map[string]any{"id": task.Key}

	// When the CLI calls the tool, it gets an error and the Owner gets a Question.
	first := d.send(t, id, "first")
	active := awaitAcpMCP(t, project, "resume")
	if result := callAcpTask(t, connectAcpMCP(t, active), args); !result.IsError || !strings.Contains(acpMCPText(t, result), "asked the Owner") {
		t.Fatalf("expected a request for Owner approval: %v", result)
	}
	finishAcpMCP(t, release, d, first)
	q := d.awaitQuestion(t, id, "open")
	if err := os.Remove(filepath.Join(project, "acp-mcp-resume")); err != nil {
		t.Fatal(err)
	}

	// Then the Owner's answer allows exactly one matching call on the next turn.
	second := d.answer(t, id, q.ID, "Allow task_read once", http.StatusAccepted)
	next := awaitAcpMCP(t, project, "resume")
	client := connectAcpMCP(t, next)
	assertAcpTask(t, client, task)
	if duplicate := callAcpTask(t, client, args); !duplicate.IsError {
		t.Fatal("a second call used the same approval")
	}
	finishAcpMCP(t, release, d, second)
}

func holdAcpMCP(t *testing.T, project string) *os.File {
	t.Helper()
	if err := os.WriteFile(filepath.Join(project, "acp-capture-mcp"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	gate := filepath.Join(project, "acp-release")
	if err := syscall.Mkfifo(gate, 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(gate, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file
}

type acpMCPCredentials struct{ URL, Token, SessionID string }

func awaitAcpMCP(t *testing.T, project, method string) acpMCPCredentials {
	t.Helper()
	var p struct {
		Params struct {
			SessionID string `json:"sessionId"`
			Servers   []struct {
				Name    string   `json:"name"`
				Type    string   `json:"type"`
				Command string   `json:"command"`
				Args    []string `json:"args"`
				Env     []struct {
					Name  string `json:"name"`
					Value string `json:"value"`
				} `json:"env"`
			} `json:"mcpServers"`
		} `json:"params"`
	}
	eventually(t, "ACP MCP "+method+" configuration", func() (bool, any) {
		data, err := os.ReadFile(filepath.Join(project, "acp-mcp-"+method))
		return err == nil && json.Unmarshal(data, &p) == nil, err
	})
	if len(p.Params.Servers) != 1 {
		t.Fatalf("ACP %s: expected one MCP server, got %d", method, len(p.Params.Servers))
	}
	s := p.Params.Servers[0]
	if s.Type != "stdio" {
		t.Fatalf("ACP %s: expected MCP server type stdio, got %q", method, s.Type)
	}
	exe, err := os.Executable()
	if err != nil || s.Name != "dex" || s.Command != exe || !slices.Equal(s.Args, []string{"acp-mcp-bridge"}) {
		t.Fatalf("ACP %s: expected Dex bridge with this executable", method)
	}
	result := acpMCPCredentials{SessionID: p.Params.SessionID}
	for _, env := range s.Env {
		switch env.Name {
		case "DEX_MCP_URL":
			result.URL = env.Value
		case "DEX_MCP_TOKEN":
			result.Token = env.Value
		}
	}
	if result.URL == "" || !strings.HasPrefix(result.Token, "dex_at_") {
		t.Fatalf("ACP %s: missing bridge credentials", method)
	}
	return result
}

func finishAcpMCP(t *testing.T, release *os.File, d *dex, id string) {
	t.Helper()
	if _, err := release.WriteString("release\n"); err != nil {
		t.Fatal(err)
	}
	waitAnswer(t, d, id)
}

func (c acpMCPCredentials) requireStatus(t *testing.T, endpoint, method string, want int) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != want {
		t.Fatalf("%s %s: status %d, want %d", method, endpoint, resp.StatusCode, want)
	}
}

func connectAcpMCP(t *testing.T, c acpMCPCredentials) *mcp.ClientSession {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "acp-mcp-bridge")
	cmd.Env = []string{"DEX_MCP_URL=" + c.URL, "DEX_MCP_TOKEN=" + c.Token}
	cmd.Stderr = os.Stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "acp-fixture", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.CommandTransport{Command: cmd}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func callAcpTask(t *testing.T, session *mcp.ClientSession, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "task_read", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func acpMCPText(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	if len(result.Content) == 1 {
		if text, ok := result.Content[0].(*mcp.TextContent); ok {
			return text.Text
		}
	}
	t.Fatalf("expected one text result: %v", result)
	return ""
}

func assertAcpTask(t *testing.T, session *mcp.ClientSession, task api.TaskSummary) {
	t.Helper()
	result := callAcpTask(t, session, map[string]any{"id": task.Key})
	text := acpMCPText(t, result)
	if result.IsError || !strings.Contains(text, task.Title) {
		t.Fatalf("Task read failed: %s", text)
	}
}

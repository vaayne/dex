package app_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUserClaudeAcpDisablesConflictingToolsOnNewAndResume(t *testing.T) {
	t.Parallel()
	// Given a local Claude adapter and an active Dex MCP bridge.
	d := startDex(t, t.TempDir(), "")
	program := filepath.Join(t.TempDir(), "claude-agent-acp")
	fixture := strings.Replace(acpSessionCLI, `[ "$*" = acp ]`, `[ "$#" = 0 ]`, 1)
	if err := os.WriteFile(program, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPut, "/api/settings/providers/"+acpProviderID, map[string]string{"api": "acp", "command": program}, nil)
	project := t.TempDir()
	release := holdAcpMCP(t, project)
	id := newMachineACPSession(t, d, "", project)

	// When the user sends a turn, both setup calls set only the tool filter.
	turn := d.send(t, id, "Use the CLI with Dex tools")
	want := jsontext.Value(`{"claudeCode":{"options":{"disallowedTools":["Agent","ListAgents","SendMessage","ScheduleWakeup","CronCreate","CronDelete","CronList","RemoteTrigger","Monitor","TaskStop","EnterWorktree","ExitWorktree","SendToProject","SendToProjectContext","PushNotification","Skill","McpTaskCheck","ReportFindings","DesignSync","EnterPlanMode","ExitPlanMode"]}}}`)
	if err := want.Canonicalize(); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"new", "resume"} {
		awaitAcpMCP(t, project, method)
		var wire struct {
			Params struct {
				Meta jsontext.Value `json:"_meta"`
			} `json:"params"`
		}
		if err := json.Unmarshal([]byte(waitTaskFile(t, filepath.Join(project, "acp-mcp-"+method))), &wire); err != nil {
			t.Fatal(err)
		}
		if err := wire.Params.Meta.Canonicalize(); err != nil || string(wire.Params.Meta) != string(want) {
			t.Fatalf("session/%s metadata = %s; want %s (%v)", method, wire.Params.Meta, want, err)
		}
	}
	finishAcpMCP(t, release, d, turn)
}

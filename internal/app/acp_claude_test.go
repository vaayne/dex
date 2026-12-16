package app_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/api"
)

func TestUserClaudeAcpAppendsBotInstructionsAndFiltersTools(t *testing.T) {
	t.Parallel()
	// Given a local Claude adapter and an active Dex MCP bridge.
	d := startDex(t, t.TempDir(), "")
	program := filepath.Join(t.TempDir(), "claude-agent-acp")
	fixture := strings.Replace(acpSessionCLI, `[ "$*" = acp ]`, `[ "$#" = 0 ]`, 1)
	if err := os.WriteFile(program, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPut, "/api/settings/providers/"+acpProviderID, map[string]string{"api": "acp", "command": program}, nil)
	const instructions = "Start every reply with DEX-APPEND."
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.Instructions = instructions
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil)
	project := t.TempDir()
	writeFile(t, filepath.Join(project, "AGENTS.md"), "Do not send these project instructions.")
	release := holdAcpMCP(t, project)
	id := newMachineACPSession(t, d, "", project)

	// When the user sends a turn, both setup calls filter tools and append the Bot instructions.
	turn := d.send(t, id, "Use the CLI with Dex tools")
	want := jsontext.Value(`{"claudeCode":{"options":{"disallowedTools":["Agent","ListAgents","SendMessage","ScheduleWakeup","CronCreate","CronDelete","CronList","RemoteTrigger","Monitor","TaskStop","EnterWorktree","ExitWorktree","SendToProject","SendToProjectContext","PushNotification","Skill","McpTaskCheck","ReportFindings","DesignSync","EnterPlanMode","ExitPlanMode"]}}}`)
	if err := want.Canonicalize(); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"new", "resume"} {
		awaitAcpMCP(t, project, method)
		var wire struct {
			Params struct {
				Meta         jsontext.Value `json:"_meta"`
				SystemPrompt jsontext.Value `json:"systemPrompt"`
			} `json:"params"`
		}
		if err := json.Unmarshal([]byte(waitTaskFile(t, filepath.Join(project, "acp-mcp-"+method))), &wire); err != nil {
			t.Fatal(err)
		}
		if err := wire.Params.Meta.Canonicalize(); err != nil || string(wire.Params.Meta) != string(want) {
			t.Fatalf("session/%s metadata = %s; want %s (%v)", method, wire.Params.Meta, want, err)
		}
		text := acpNativePromptText(t, wire.Params.SystemPrompt)
		for _, want := range []string{"You are the main bot loop", instructions, "tool_search, call_tool, and codemode (mcp__dex__<tool>", "Start background commands with monitor_create and no schedule."} {
			if !strings.Contains(text, want) {
				t.Errorf("session/%s prompt does not include %q", method, want)
			}
		}
	}
	finishAcpMCP(t, release, d, turn)
}

func TestUserWorksInAnotherRunnerWithClaudeAcp(t *testing.T) {
	t.Parallel()
	// Given a Claude CLI on a Machine and a non-default project on Local.
	d := startDex(t, t.TempDir(), "")
	m, exe := bridgedAcpMachine(t, d)
	program := filepath.Join(m.state, "claude-agent-acp")
	fixture := strings.Replace(acpSessionCLI, `[ "$*" = acp ]`, `[ "$#" = 0 ]`, 1)
	if err := os.WriteFile(program, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	saveMachineACP(t, d, m, map[string]string{"api": "acp", "command": program, "runnerId": m.envID})
	project := t.TempDir()
	file := filepath.Join(project, "note")
	writeFile(t, file, "remote project note")
	id := newMachineACPSession(t, d, "local", project)
	w := d.watch(t, id)
	d.send(t, id, "first")
	w.until(t, "first reply", answered("new: first"))
	d.waitSettled(t, id)
	root := filepath.Join(m.state, "acp-sessions", "default", fmt.Sprint(id))
	first := readAcpBinding(t, d, id)
	cwd := first.Cwd
	if filepath.Dir(cwd) != root || first.RunnerID != m.envID {
		t.Fatalf("unexpected CLI location: %s %q", first.RunnerID, cwd)
	}
	var details api.Session
	d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d", id), nil, &details)
	if details.AcpHandoff != nil && *details.AcpHandoff {
		t.Fatal("unchanged workdir should resume the CLI session")
	}

	// When Claude resumes, its built-in tools cannot access the project.
	release := holdAcpMCP(t, cwd)
	turn := d.send(t, id, "read note")
	client := connectAcpMCP(t, awaitAcpMCPFor(t, cwd, "resume", exe))
	var wire struct {
		Params struct {
			Cwd          string         `json:"cwd"`
			SystemPrompt jsontext.Value `json:"systemPrompt"`
			Meta         struct {
				ClaudeCode struct {
					Options struct {
						Disallowed []string `json:"disallowedTools"`
					} `json:"options"`
				} `json:"claudeCode"`
			} `json:"_meta"`
		} `json:"params"`
	}
	if err := json.Unmarshal([]byte(waitTaskFile(t, filepath.Join(cwd, "acp-mcp-resume"))), &wire); err != nil {
		t.Fatal(err)
	}
	if wire.Params.Cwd != cwd || cwd == project {
		t.Fatalf("CLI cwd = %q, want %q", wire.Params.Cwd, cwd)
	}
	prompt := acpNativePromptText(t, wire.Params.SystemPrompt)
	for _, want := range []string{"Your workdir is on Runner local", project, "Omit runnerId", "runner_read", "runner_write", "runner_edit", "runner_bash"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("missing workdir guidance %q", want)
		}
	}
	if strings.Contains(prompt, "Use your file and shell tools here") {
		t.Error("conflicting local guidance")
	}
	for tool := range strings.FieldsSeq("Bash BashOutput KillShell Read Write Edit MultiEdit NotebookEdit Glob Grep LS") {
		if !slices.Contains(wire.Params.Meta.ClaudeCode.Options.Disallowed, tool) {
			t.Errorf("Claude still allows %s", tool)
		}
	}
	// Then the bridge reads the project file on the Session Runner.
	// Without runnerId, a relative path starts in the workdir.
	if got := requireAcpDirectText(t, client, "runner_read", map[string]any{"path": "note"}); !strings.Contains(got, "remote project note") {
		t.Fatalf("runner_read: %q", got)
	}
	if got := requireAcpDirectText(t, client, "runner_bash", map[string]any{"command": "pwd"}); !strings.Contains(got, project) {
		t.Fatalf("runner_bash without runnerId did not start in the workdir %q: %q", project, got)
	}
	finishAcpMCP(t, release, d, turn)
	d.waitSettled(t, id)
	// A project change starts a new CLI session with the previous history.
	d.must(t, http.MethodPut, sessionPath(id, "project"), map[string]string{"cwd": t.TempDir()}, nil)
	d.send(t, id, "after switch")
	w.until(t, "new CLI session with handoff", answeredWith("new: Context from earlier in this Dex session:"))
	if next := readAcpBinding(t, d, id); next.Cwd == cwd || next.ExternalID == first.ExternalID {
		t.Fatal("project change reused the previous CLI directory or session")
	}
}

package app_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/app"
	"github.com/recally-io/dex/internal/db/sqlc"
)

func TestUserKeepsDexInstructionsAcrossAcpTurns(t *testing.T) {
	t.Parallel()
	// Given a Bot with its own instructions, project rules, memory, and a project skill.
	dir, project := t.TempDir(), t.TempDir()
	d := startDex(t, dir, "")
	registerAcpProvider(t, d)
	const botRule, projectRule, memoryFact, skillDesc = "Use the fixture bot rules.", "Use the fixture project rules.", "Fixture memory is blue.", "Fixture project skill."
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.Instructions = botRule
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil)
	projectRules := filepath.Join(project, "AGENTS.md")
	writeFile(t, projectRules, projectRule)
	memory := filepath.Join(dir, "memory", "MEMORY.md")
	writeFile(t, memory, "- "+memoryFact+"\n")
	writeSkill(t, filepath.Join(project, ".agents", "skills"), "fixture", "name: fixture\ndescription: "+skillDesc)
	native := d.newSession(t).ID
	d.must(t, http.MethodPut, sessionPath(native, "settings"), map[string]string{"provider": "faux", "modelId": "prompt"}, nil)
	d.must(t, http.MethodPut, sessionPath(native, "project"), map[string]string{"cwd": project}, nil)
	nativeText := waitAnswer(t, d, d.send(t, native, `Use the fixture bot rules\.|Use the fixture project rules\.|Fixture memory is blue\.|Fixture project skill\.`))
	release := holdAcpMCP(t, project)
	id := newMachineACPSession(t, d, "", project)
	first := d.send(t, id, "First turn")
	opened := awaitAcpMCP(t, project, "new")
	active := awaitAcpMCP(t, project, "resume")
	system := dexModeSetup(t, project, "new")
	if opened.Token != active.Token || system != dexModeSetup(t, project, "resume") {
		t.Fatal("new and resume changed the prompt or grant within the turn")
	}
	for _, fact := range []string{botRule, projectRule, memoryFact, skillDesc} {
		if !strings.Contains(system, fact) || !strings.Contains(nativeText, fact) {
			t.Errorf("missing native or ACP system content: %q (native: %q, ACP: %t)", fact, nativeText, strings.Contains(system, fact))
		}
	}
	finishAcpMCP(t, release, d, first)

	// A binding made without Dex instructions is replaced once and carries the handoff.
	db := controlWriteDB(t, dir)
	if _, err := db.ExecContext(t.Context(), "UPDATE acp_bindings SET instructions_digest = '' WHERE session_id = ?", id); err != nil {
		t.Fatal(err)
	}
	send := func(input string) (string, acpMCPCredentials, string) {
		t.Helper()
		for _, file := range []string{"acp-mcp-resume", "acp-mcp-prompt"} {
			if err := os.Remove(filepath.Join(project, file)); err != nil {
				t.Fatal(err)
			}
		}
		turn := d.send(t, id, input)
		cred := awaitAcpMCP(t, project, "resume")
		dexModeSetup(t, project, "resume")
		var wire struct {
			Params struct {
				Prompt []struct {
					Text string `json:"text"`
				} `json:"prompt"`
			} `json:"params"`
		}
		if err := json.Unmarshal([]byte(waitTaskFile(t, filepath.Join(project, "acp-mcp-prompt"))), &wire); err != nil {
			t.Fatal(err)
		}
		if len(wire.Params.Prompt) != 1 {
			t.Fatalf("invalid prompt: %+v", wire.Params.Prompt)
		}
		return turn, cred, wire.Params.Prompt[0].Text
	}
	turn, replacement, prompt := send("Replace the old binding")
	if replacement.SessionID == active.SessionID || !strings.Contains(prompt, "Assistant: new: First turn") {
		t.Fatalf("expected a replacement with handoff, got %q", prompt)
	}
	finishAcpMCP(t, release, d, turn)

	// Changing memory sends only the changed section and keeps the replacement session.
	writeFile(t, memory, "- Fixture memory is green.\n")
	turn, resumed, prompt := send("Use the new memory")
	if resumed.SessionID != replacement.SessionID || resumed.Token == replacement.Token || !strings.HasPrefix(prompt, `Updated system prompt section "memory":`) || strings.Count(prompt, "system prompt section") != 1 || !strings.Contains(prompt, "Fixture memory is green.") || !strings.HasSuffix(prompt, "\n\nUse the new memory") {
		t.Fatalf("expected a single memory update on resume, got %q", prompt)
	}
	finishAcpMCP(t, release, d, turn)
	if err := os.Remove(memory); err != nil {
		t.Fatal(err)
	}
	turn, _, prompt = send("Remove the memory")
	if prompt != "Removed system prompt section \"memory\".\n\nRemove the memory" {
		t.Fatalf("expected a memory removal, got %q", prompt)
	}
	finishAcpMCP(t, release, d, turn)

	// Changing project instructions creates a fresh system prompt without old updates.
	writeFile(t, projectRules, "Apply the new project rules.")
	turn, changed, prompt := send("Use the new project rules")
	if changed.SessionID == resumed.SessionID || !strings.HasPrefix(prompt, "Context from earlier in this Dex session:") || strings.HasPrefix(prompt, "Removed system prompt section") || !strings.Contains(dexModeSetup(t, project, "new"), "Apply the new project rules.") {
		t.Fatalf("expected a fresh prompt and handoff, got %q", prompt)
	}
	finishAcpMCP(t, release, d, turn)
}

func dexModeSetup(t *testing.T, project, method string) string {
	t.Helper()
	var wire struct {
		Params struct {
			SystemPrompt struct {
				Mode    string `json:"mode"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"systemPrompt"`
			Meta jsontext.Value `json:"_meta"`
		} `json:"params"`
	}
	if err := json.Unmarshal([]byte(waitTaskFile(t, filepath.Join(project, "acp-mcp-"+method))), &wire); err != nil {
		t.Fatal(err)
	}
	p := wire.Params.SystemPrompt
	if p.Mode != "override" || len(p.Content) != 1 || p.Content[0].Type != "text" || !strings.Contains(p.Content[0].Text, "mcp__dex__<tool>") || !strings.Contains(p.Content[0].Text, "run_in_background") {
		t.Fatalf("session/%s did not use the Dex system prompt", method)
	}
	var meta struct {
		ClaudeCode struct {
			Options struct {
				SettingSources  []string `json:"settingSources"`
				StrictMcpConfig bool     `json:"strictMcpConfig"`
				DisallowedTools []string `json:"disallowedTools"`
			} `json:"options"`
		} `json:"claudeCode"`
	}
	want := strings.Fields("Agent ListAgents SendMessage ScheduleWakeup CronCreate CronDelete CronList RemoteTrigger Monitor TaskStop EnterWorktree ExitWorktree SendToProject SendToProjectContext PushNotification Skill McpTaskCheck ReportFindings DesignSync EnterPlanMode ExitPlanMode")
	if err := json.Unmarshal(wire.Params.Meta, &meta, json.RejectUnknownMembers(true)); err != nil {
		t.Fatal(err)
	}
	options := meta.ClaudeCode.Options
	if options.SettingSources == nil || len(options.SettingSources) != 0 || !options.StrictMcpConfig || !slices.Equal(options.DisallowedTools, want) {
		t.Fatalf("session/%s metadata = %s", method, wire.Params.Meta)
	}
	return p.Content[0].Text
}

func TestUserCannotSendDexPromptWithoutVerifiedAdapterAndBridge(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"unverified", "other-version", "no bridge"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			// Given an unverified adapter or an embedded app without a local bridge.
			d := startDexWithBridge(t, app.Config{DataDir: t.TempDir()}, t.TempDir(), mode != "no bridge")
			registerAcpProvider(t, d)
			project := t.TempDir()
			if mode != "no bridge" {
				writeFile(t, filepath.Join(project, "acp-"+mode), "")
			}
			id := newMachineACPSession(t, d, "", project)
			// When the user sends input, Dex rejects it before session/prompt.
			turn := d.send(t, id, "Do not send this input")
			q := sqlc.New(sessionDB(t, d))
			eventually(t, "Dex mode receipt", func() (bool, any) {
				receipt, err := q.GetSubmission(t.Context(), turn)
				if err != nil || receipt.Status == "pending" {
					return false, receipt
				}
				if receipt.Status != "unanswered" || !strings.Contains(receipt.Reason.String, "not supported in Dex mode") {
					t.Fatalf("expected Dex mode rejection: %+v", receipt)
				}
				if mode == "other-version" && !strings.Contains(receipt.Reason.String, "claude-agent-acp 0.114.1-preview.1") {
					t.Fatalf("rejection did not identify the supported version: %s", receipt.Reason.String)
				}
				return true, receipt
			})
			if _, err := os.Stat(filepath.Join(project, "acp-prompts")); !os.IsNotExist(err) {
				t.Fatalf("CLI received a prompt: %v", err)
			}
		})
	}
}

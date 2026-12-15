package app_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"uuid"

	"github.com/recally-io/dex/internal/app"
	"github.com/recally-io/dex/internal/runner/runnertest"
)

func TestUserManagesRunnerSlugIDsAndResolvesByNameOverHTTPAndTools(t *testing.T) {
	t.Parallel()
	sshFix := runnertest.NewFakeSSH(t)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), Home: t.TempDir(), SSHProgram: sshFix.SSHProgram})

	// Given Runners created with custom slug ID, auto-slugified ID, collision suffix, and non-ASCII fallback.
	var custom, auto1, auto2, nonASCII apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"id": "prod-ssh", "name": "Prod SSH", "kind": "ssh", "config": map[string]any{"host": "prod.internal", "user": "dev"},
	}, &custom, http.StatusCreated)
	if custom.ID != "prod-ssh" {
		t.Fatalf("custom runner ID = %q, want prod-ssh", custom.ID)
	}
	d.must(t, http.MethodPost, "/api/settings/runners/"+custom.ID+"/test", nil, nil)

	// Duplicate custom ID returns 409; invalid format, reserved ID, and name "local" return 400.
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"id": "prod-ssh", "name": "Dup Custom", "kind": "runner",
	}, nil, http.StatusConflict)
	for _, bad := range []map[string]any{
		{"id": "Bad_ID", "name": "Valid", "kind": "runner"},
		{"id": "local", "name": "Valid", "kind": "runner"},
		{"id": "probe", "name": "Valid", "kind": "runner"},
		{"id": "ssh-config", "name": "Valid", "kind": "runner"},
		{"name": "Local", "kind": "runner"},
	} {
		d.must(t, http.MethodPost, "/api/settings/runners", bad, nil, http.StatusBadRequest)
	}

	// Auto-slugify and suffix increment on name collision.
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "Dev Box", "kind": "runner",
	}, &auto1, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "dev box", "kind": "runner",
	}, &auto2, http.StatusCreated)
	if auto1.ID != "dev-box" || auto2.ID != "dev-box-2" {
		t.Fatalf("auto slug IDs = %q, %q; want dev-box, dev-box-2", auto1.ID, auto2.ID)
	}

	// Pure non-ASCII name falls back to r-<8hex>.
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "测试机器", "kind": "runner",
	}, &nonASCII, http.StatusCreated)
	if !regexp.MustCompile(`^r-[0-9a-f]{8}$`).MatchString(nonASCII.ID) {
		t.Fatalf("non-ASCII fallback ID = %q", nonASCII.ID)
	}

	// Update cannot change ID or rename to "local".
	d.must(t, http.MethodPut, "/api/settings/runners/"+auto1.ID, map[string]any{
		"id": "renamed-id", "name": "Dev Box", "kind": "runner",
	}, nil, http.StatusBadRequest)
	d.must(t, http.MethodPut, "/api/settings/runners/"+auto1.ID, map[string]any{
		"name": "LOCAL", "kind": "runner",
	}, nil, http.StatusBadRequest)

	// Bots resolve Runner by unique name and "LOCAL", storing canonical IDs.
	var createdBot apiBot
	d.must(t, http.MethodPost, "/api/bots", map[string]any{
		"name": "Builder", "runnerId": "  prod ssh ",
	}, &createdBot, http.StatusCreated)
	if createdBot.RunnerID != custom.ID {
		t.Fatalf("created bot runnerId = %q, want %q", createdBot.RunnerID, custom.ID)
	}
	// Duplicate name is rejected on bot create.
	d.must(t, http.MethodPost, "/api/bots", map[string]any{
		"name": "Ambiguous", "runnerId": "Dev Box",
	}, nil, http.StatusBadRequest)
	// Updating bot with "LOCAL" normalizes to empty stored runnerId.
	d.must(t, http.MethodPut, "/api/bots/"+createdBot.ID, map[string]any{
		"name": "Builder", "thinkingLevel": "off", "runnerId": "LOCAL",
	}, nil)
	d.must(t, http.MethodGet, "/api/bots/"+createdBot.ID, nil, &createdBot)
	if createdBot.RunnerID != "" {
		t.Fatalf("local bot runnerId = %q, want empty", createdBot.RunnerID)
	}

	// MCP bot_create and bot_update normalize Runner name to canonical ID.
	d.setModel(t, "tool")
	toolSess := d.newSession(t).ID
	var toolBot struct {
		ID       string `json:"id"`
		RunnerID string `json:"runnerId"`
	}
	taskToolJSON(t, d, toolSess, "bot_create", map[string]any{"name": "Tool Bot", "runnerId": "Prod SSH"}, &toolBot)
	if toolBot.RunnerID != custom.ID {
		t.Fatalf("bot_create runnerId = %q, want %q", toolBot.RunnerID, custom.ID)
	}
	taskToolJSON(t, d, toolSess, "bot_update", map[string]any{"bot": toolBot.ID, "runnerId": "测试机器"}, &toolBot)
	if toolBot.RunnerID != nonASCII.ID {
		t.Fatalf("bot_update runnerId = %q, want %q", toolBot.RunnerID, nonASCII.ID)
	}

	// Session SetRunner and Fork resolve Runner name and store canonical ID.
	fresh := d.newSession(t).ID
	var selected struct {
		RunnerID string `json:"runnerId"`
	}
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/default/sessions/%d/runner", fresh), map[string]any{"runnerId": "Prod SSH"}, &selected)
	if selected.RunnerID != custom.ID {
		t.Fatalf("SetRunner by name stored %q, want %q", selected.RunnerID, custom.ID)
	}
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/default/sessions/%d/runner", fresh), map[string]any{"runnerId": "Dev Box"}, nil, http.StatusBadRequest)

	// session_new and session_fork tools resolve Runner name to canonical ID.
	var child struct {
		ID string `json:"id"`
	}
	taskToolJSON(t, d, toolSess, "session_new", map[string]any{
		"title": "SSH Child", "message": `printf %s "${REMOTE_SSH_MARKER:-local}"`,
		"provider": "faux", "modelId": "bash", "runnerId": "prod ssh",
	}, &child)
	var childView struct {
		RunnerID string `json:"runnerId"`
	}
	d.must(t, http.MethodGet, "/api/bots/default/sessions/"+child.ID, nil, &childView)
	if childView.RunnerID != custom.ID {
		t.Fatalf("session_new stored runnerId = %q, want %q", childView.RunnerID, custom.ID)
	}
	childID, err := strconv.ParseInt(child.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	d.watch(t, childID).until(t, "SSH child answered", answered("bash: ssh-fake-ok"))

	var forkedChild struct {
		ID string `json:"id"`
	}
	taskToolJSON(t, d, toolSess, "session_fork", map[string]any{
		"id": child.ID, "message": "echo forked", "runnerId": "LOCAL",
	}, &forkedChild)
	d.must(t, http.MethodGet, "/api/bots/default/sessions/"+forkedChild.ID, nil, &childView)
	if childView.RunnerID != "local" {
		t.Fatalf("session_fork stored runnerId = %q, want local", childView.RunnerID)
	}

	// MCP automation_create and automation_update resolve SSH Runner name and normalize to canonical ID.
	var toolAuto struct {
		ID       string `json:"id"`
		RunnerID string `json:"runnerId"`
	}
	taskToolJSON(t, d, toolSess, "automation_create", map[string]any{
		"name": "Tool SSH Job", "prompt": "check", "schedule": map[string]any{"kind": "daily", "time": "09:00"},
		"timeZone": "UTC", "runnerId": "Prod SSH",
	}, &toolAuto)
	if toolAuto.RunnerID != custom.ID {
		t.Fatalf("automation_create runnerId = %q, want %q", toolAuto.RunnerID, custom.ID)
	}
	taskToolJSON(t, d, toolSess, "automation_update", map[string]any{
		"id": toolAuto.ID, "runnerId": "LOCAL",
	}, &toolAuto)
	if toolAuto.RunnerID != "local" {
		t.Fatalf("automation_update runnerId = %q, want local", toolAuto.RunnerID)
	}

	// HTTP fork idempotency replay works when passing Runner name.
	d.setModel(t, "echo")
	src := d.newSession(t).ID
	w := d.watch(t, src)
	d.send(t, src, "hello fork")
	w.until(t, "fork source answered", answered("echo: hello fork"))
	entry := findItem(t, &w.tr, "assistant", "echo: hello fork").EntryID
	opID := uuid.NewV7().String()
	var fork1, fork2 struct {
		SessionID int64 `json:"sessionId"`
	}
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/fork", src), map[string]any{
		"id": opID, "entryId": entry, "runnerId": "Prod SSH",
	}, &fork1, http.StatusCreated)
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/fork", src), map[string]any{
		"id": opID, "entryId": entry, "runnerId": "prod ssh",
	}, &fork2, http.StatusCreated)
	if fork2.SessionID != fork1.SessionID {
		t.Fatalf("fork replay mismatch: fork1=%+v fork2=%+v", fork1, fork2)
	}
	var forkView struct {
		RunnerID string `json:"runnerId"`
	}
	d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d", fork1.SessionID), nil, &forkView)
	if forkView.RunnerID != custom.ID {
		t.Fatalf("fork1 runnerId = %q, want %q", forkView.RunnerID, custom.ID)
	}

	// Automations (HTTP & MCP) resolve SSH Runner by name and store canonical ID.
	var autoResp routineRunner
	d.must(t, http.MethodPost, "/api/bots/default/automations", map[string]any{
		"name": "Named SSH Job", "prompt": "check", "schedule": map[string]any{"kind": "daily", "time": "09:00"},
		"timeZone": "UTC", "session": "new", "enabled": true, "runnerId": "Prod SSH",
	}, &autoResp, http.StatusCreated)
	if autoResp.RunnerID != custom.ID {
		t.Fatalf("automation create runnerId = %q, want %q", autoResp.RunnerID, custom.ID)
	}
	d.must(t, http.MethodPut, "/api/bots/default/automations/"+autoResp.ID, map[string]any{
		"name": "Named SSH Job", "prompt": "check", "schedule": map[string]any{"kind": "daily", "time": "09:00"},
		"timeZone": "UTC", "session": "new", "enabled": true, "runnerId": "LOCAL",
	}, &autoResp)
	if autoResp.RunnerID != "local" {
		t.Fatalf("automation update LOCAL runnerId = %q, want local", autoResp.RunnerID)
	}
	// Ambiguous or non-SSH runner by name fails with 400.
	for _, badRef := range []string{"Dev Box", "测试机器"} {
		d.must(t, http.MethodPost, "/api/bots/default/automations", map[string]any{
			"name": "Bad Job", "prompt": "check", "schedule": map[string]any{"kind": "daily", "time": "09:00"},
			"timeZone": "UTC", "session": "new", "enabled": true, "runnerId": badRef,
		}, nil, http.StatusBadRequest)
	}
}

func TestUserCallsRunnerToolsByNameAndCaseInsensitiveLocalFromAcp(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	sshFix := runnertest.NewFakeSSH(t)
	d := startDexWith(t, app.Config{DataDir: dir, Home: t.TempDir(), SSHProgram: sshFix.SSHProgram})
	registerAcpProvider(t, d)

	var sshRunner apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"id": "build-ssh", "name": "Build SSH", "kind": "ssh", "config": map[string]any{"host": "build.internal", "user": "dev"},
	}, &sshRunner, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/settings/runners/"+sshRunner.ID+"/test", nil, nil)

	project := t.TempDir()
	workspace := filepath.Join(dir, "agents", "default", "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	release := holdAcpMCP(t, project)
	id := newMachineACPSession(t, d, "", project)
	turn := d.send(t, id, "Use runner tools by name")
	client := connectAcpMCP(t, awaitAcpMCP(t, project, "resume"))
	setup := waitTaskFile(t, filepath.Join(project, "acp-mcp-resume"))
	if !strings.Contains(setup, "You work on Runner local.") || strings.Contains(setup, "local (local)") {
		t.Fatalf("ACP local prompt = %q", setup)
	}

	// Case-insensitive "LOCAL" resolves to local runner.
	if got := requireAcpDirectText(t, client, "runner_bash", map[string]any{
		"runnerId": " LOCAL ", "command": "pwd",
	}); !strings.Contains(got, workspace) {
		t.Fatalf("runner_bash LOCAL = %q, want %q", got, workspace)
	}

	// Calling remote SSH Runner by unique display name executes on that Runner.
	if got := requireAcpDirectText(t, client, "runner_bash", map[string]any{
		"runnerId": "build ssh", "command": `printf %s "${REMOTE_SSH_MARKER:-local}"`,
	}); !strings.Contains(got, "ssh-fake-ok") {
		t.Fatalf("runner_bash by name = %q, want ssh-fake-ok", got)
	}

	// Calling again by canonical ID works cleanly on the shared lease.
	if got := requireAcpDirectText(t, client, "runner_bash", map[string]any{
		"runnerId": sshRunner.ID, "command": `printf %s "${REMOTE_SSH_MARKER:-local}"`,
	}); !strings.Contains(got, "ssh-fake-ok") {
		t.Fatalf("runner_bash by ID = %q, want ssh-fake-ok", got)
	}

	finishAcpMCP(t, release, d, turn)
}

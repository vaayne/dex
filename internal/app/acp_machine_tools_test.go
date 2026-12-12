package app_test

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
	"github.com/recally-io/dex/internal/session"
)

func TestUserCallsDexToolsFromAcpOnAMachine(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("dex-agent cannot run as root")
	}
	// Given a Machine connected through a reverse proxy that preserves a public Host.
	dir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dir, AutomationCheck: 100 * time.Millisecond})
	m := enrollMachine(t, d)
	upstream, err := url.Parse(d.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(upstream)
		r.Out.Host = "dex.example.test"
	}})
	t.Cleanup(proxy.Close)
	exe := startAcpDexAgent(t, m, proxy.URL)
	m.waitOnline(d, true)
	saveMachineACP(t, d, m, machineACPInput(t, m))
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"assigneeBotId": "default", "title": "Machine task fixture"}, &task, http.StatusCreated)
	workspace := m.botWorkspace("default")
	if err := os.MkdirAll(filepath.Join(workspace, "subdir"), 0o700); err != nil {
		t.Fatal(err)
	}
	release := holdAcpMCP(t, workspace)
	id := newMachineACPSession(t, d, m.envID, "")

	// When the CLI opens and resumes its session, the advertised bridge reads the Task.
	turn := d.send(t, id, "Call Dex tools")
	opened := awaitAcpMCPFor(t, workspace, "new", exe)
	active := awaitAcpMCPFor(t, workspace, "resume", exe)
	if active.URL != proxy.URL+"/machine/"+m.envID+"/mcp" || opened.URL != active.URL || opened.Token != active.Token {
		t.Fatalf("new and resume must share the turn grant at the Machine endpoint; got %s", active.URL)
	}
	client := connectAcpMCP(t, active)
	assertAcpTask(t, client, task)
	for _, auth := range []string{"", "Bearer " + m.token, active.Token} {
		requireAcpUnauthorized(t, active.URL, http.MethodPost, auth)
	}

	// The Process uses a relative directory. The Monitor reads its marker from the Machine workspace.
	process := callAcpTool(t, client, "monitor_create", map[string]any{"type": "process",
		"cwd": "subdir", "command": "printf machine > marker", "wake": "none",
	})
	if process.IsError {
		t.Fatal(acpMCPText(t, process))
	}
	eventually(t, "Process writes to the Machine workspace", func() (bool, any) {
		data, err := os.ReadFile(filepath.Join(workspace, "subdir", "marker"))
		return err == nil && string(data) == "machine", err
	})
	const prompt = "Machine Monitor read the marker"
	result := callAcpTool(t, client, "monitor_create", map[string]any{
		"type": "check", "delaySeconds": 300, "prompt": prompt, "command": `test "$(cat subdir/marker)" = machine && exit 10`,
	})
	var info session.MonitorInfo
	text := acpMCPText(t, result)
	if result.IsError || json.Unmarshal([]byte(text), &info) != nil || info.ID == "" {
		t.Fatalf("monitor_create: %s", text)
	}
	monitorID := strings.TrimPrefix(info.ID, "schedule-")
	if _, err := controlWriteDB(t, dir).ExecContext(t.Context(), "UPDATE monitors SET due_at = ? WHERE id = ?", time.Now().UnixMilli(), monitorID); err != nil {
		t.Fatal(err)
	}

	// Then the old grant stops working and the Monitor wakes the same CLI session.
	finishAcpMCP(t, release, d, turn)
	active.requireUnauthorized(t, active.URL, http.MethodPost)
	wake := awaitAcpInputs(t, workspace, 2)[1]
	if wake.session != active.SessionID || !strings.Contains(wake.text, prompt) {
		t.Fatalf("unexpected Monitor wake: %+v", wake)
	}
	finishAcpMCP(t, release, d, "monitor:"+monitorID+":1")
}

func TestUserSyncsSkillsAndArtifactsToThePinnedAcpMachine(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("dex-agent cannot run as root")
	}
	dir := t.TempDir()
	d := startDex(t, dir, "")
	m := enrollMachine(t, d)
	exe := startAcpDexAgent(t, m, d.srv.URL)
	m.waitOnline(d, true)
	input := machineACPInput(t, m)
	// The CLI can read a path immediately, before it finishes the prompt.
	fixture := strings.Replace(acpSessionCLI, `if [ -f acp-capture-mcp ] && [ -p acp-release ]; then read -r release < acp-release; fi`, `
      if [ -p acp-release ]; then
        while IFS= read -r file; do
          [ "$file" != release ] || break
          if [ -f "$file" ]; then cat "$file" > acp-skill-proof; else printf missing > acp-skill-proof; fi
        done < acp-release
      fi`, 1)
	writeFile(t, input["command"], fixture)
	saveMachineACP(t, d, m, input)
	workspace := m.botWorkspace("default")
	t.Cleanup(func() {
		mirror := filepath.Join(workspace, ".dex", "skills")
		_ = filepath.WalkDir(mirror, func(path string, entry os.DirEntry, err error) error {
			if err == nil && entry.IsDir() {
				return os.Chmod(path, 0o700)
			}
			return err
		})
	})
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	release := holdAcpMCP(t, workspace)
	id := newMachineACPSession(t, d, "local", t.TempDir())
	turn := d.send(t, id, "Create a skill")
	client := connectAcpMCP(t, awaitAcpMCPFor(t, workspace, "resume", exe))

	// The provider pins this turn to the Machine even though the Session selected Local.
	writeFile(t, filepath.Join(workspace, "report.txt"), "machine report")
	var published deliveredArtifact
	text := requireAcpToolText(t, client, "artifact_publish", map[string]any{"path": "report.txt"})
	if err := json.Unmarshal([]byte(text), &published); err != nil || published.ID == "" {
		t.Fatalf("artifact_publish: %s (%v)", text, err)
	}
	var attached struct {
		Path string `json:"path"`
	}
	text = requireAcpToolText(t, client, "artifact_get", map[string]any{"id": published.ID})
	if err := json.Unmarshal([]byte(text), &attached); err != nil || attached.Path == "" {
		t.Fatalf("artifact_get: %s (%v)", text, err)
	}
	if body, err := os.ReadFile(filepath.Join(workspace, attached.Path)); err != nil || string(body) != "machine report" {
		t.Fatalf("Machine copy: %q (%v)", body, err)
	}
	// The returned path opens from the CLI directory, and publishing it adds the next Version.
	writeFile(t, filepath.Join(workspace, attached.Path), "machine edit")
	text = requireAcpToolText(t, client, "artifact_publish", map[string]any{"path": attached.Path, "artifactId": published.ID})
	var next deliveredArtifact
	if err := json.Unmarshal([]byte(text), &next); err != nil || next.ID != published.ID || next.Version != 2 {
		t.Fatalf("artifact_publish of the copy: %s (%v)", text, err)
	}
	if _, body := readArtifactURL(t, d, next.URL); string(body) != "machine edit" {
		t.Fatalf("Version 2 = %q", body)
	}

	const rel = "acp-skill/SKILL.md"
	const key = "agent/" + rel
	const before = "---\nname: acp-skill\ndescription: A skill from ACP\n---\nVersion one.\n"
	after := strings.Replace(before, "Version one", "Version two", 1)
	wantPath := filepath.Join(workspace, ".dex", "skills", "agent", rel)
	verifyOnMachine := func(path, expectedPath, contents string) {
		t.Helper()
		if path != expectedPath {
			t.Fatalf("skill path = %q, want %q", path, expectedPath)
		}
		if _, err := fmt.Fprintln(release, path); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the running CLI reads the returned Machine path", func() (bool, any) {
			data, err := os.ReadFile(filepath.Join(workspace, "acp-skill-proof"))
			return err == nil && string(data) == contents, string(data)
		})
	}
	verifyOnMachine(requireAcpToolText(t, client, "skill_write", map[string]any{"path": key, "content": before}), wantPath, before)
	verifyOnMachine(requireAcpToolText(t, client, "skill_edit", map[string]any{
		"path": key, "edits": []map[string]string{{"oldText": "Version one", "newText": "Version two"}},
	}), wantPath, after)
	listed := requireAcpToolText(t, client, "skill_list", map[string]any{})
	if !strings.Contains(listed, wantPath) {
		t.Fatalf("skill_list does not show the Machine path: %s", listed)
	}
	if text := requireAcpToolText(t, client, "skill_read", map[string]any{"path": key}); text != after {
		t.Fatalf("skill_read: %q", text)
	}
	repo := filepath.Join(dir, "agents", "default", ".agents", "skills")
	verifyAcpNonTextRead(t, client, "skill_read", filepath.Join(repo, "acp-skill"), "agent/acp-skill/")
	if result := callAcpTool(t, client, "skill_write", map[string]any{
		"path": "agent/acp-skill/.GiT/metadata", "content": "blocked",
	}); !result.IsError {
		t.Error("skill_write accepted a case variant of .git")
	}

	// A host Skill added after the lease opens is ready at its listed path.
	const lateRel = "late-skill/SKILL.md"
	late := strings.ReplaceAll(after, "acp-skill", "late-skill")
	if err := os.MkdirAll(filepath.Join(repo, "late-skill"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, lateRel), late)
	listed = requireAcpToolText(t, client, "skill_list", map[string]any{})
	var catalog struct {
		Skills []struct {
			Name string `json:"name"`
			Path string `json:"path"`
		} `json:"skills"`
	}
	if err := json.Unmarshal([]byte(listed), &catalog); err != nil {
		t.Fatal(err)
	}
	var returnedPath string
	for _, skill := range catalog.Skills {
		if skill.Name == "late-skill" {
			returnedPath = skill.Path
			break
		}
	}
	if data, err := os.ReadFile(returnedPath); err != nil || string(data) != late {
		t.Fatalf("newly listed Machine skill at %q: %q, %v", returnedPath, data, err)
	}
	verifyOnMachine(returnedPath, filepath.Join(workspace, ".dex", "skills", "agent", lateRel), late)
	finishAcpMCP(t, release, d, turn)
	assertAcpGitFile(t, repo, rel, after, fmt.Sprintf("Update skills from dex:default/chat/%d", id))

	if err := os.Remove(filepath.Join(workspace, "acp-mcp-resume")); err != nil {
		t.Fatal(err)
	}
	turn = d.send(t, id, "Delete the skill")
	client = connectAcpMCP(t, awaitAcpMCPFor(t, workspace, "resume", exe))
	verifyOnMachine(requireAcpToolText(t, client, "skill_delete", map[string]any{"path": key}), wantPath, "missing")
	finishAcpMCP(t, release, d, turn)
}

func startAcpDexAgent(t *testing.T, m *machine, origin string) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "dex-agent")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", exe, "./cmd/dex-agent")
	build.Dir = "../.."
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build dex-agent: %v\n%s", err, output)
	}
	state, err := json.Marshal(map[string]string{"origin": origin, "runnerId": m.envID, "token": m.token, "mode": "user"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.state, "device.json"), state, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "run", "-state", m.state, "-no-auto-update")
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir())
	cmd.Stderr = os.Stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Wait() })
	return exe
}

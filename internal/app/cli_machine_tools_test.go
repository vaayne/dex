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

func TestUserCallsDexToolsFromCLIOnAMachine(t *testing.T) {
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
	exe := startCLIDexAgent(t, m, proxy.URL)
	m.waitOnline(d, true)
	saveMachineCLI(t, d, m, machineCLIInput(t, m))
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"assigneeBotId": "default", "title": "Machine task fixture"}, &task, http.StatusCreated)
	workspace := m.botWorkspace("default")
	if err := os.MkdirAll(filepath.Join(workspace, "subdir"), 0o700); err != nil {
		t.Fatal(err)
	}
	release := holdCLIMCP(t, workspace)
	id := newMachineCLISession(t, d, m.envID, "")

	// When the CLI opens and resumes its session, the advertised bridge reads the Task.
	turn := d.send(t, id, "Call Dex tools")
	active := awaitCLIMCPFor(t, workspace, exe)
	if active.URL != proxy.URL+"/machine/"+m.envID+"/mcp" {
		t.Fatalf("new and resume must share the turn grant at the Machine endpoint; got %s", active.URL)
	}
	client := connectCLIMCP(t, active)
	assertCLITask(t, client, task)
	for _, auth := range []string{"", "Bearer " + m.token, active.Token} {
		requireCLIUnauthorized(t, active.URL, http.MethodPost, auth)
	}

	// The Process uses a relative directory. The Monitor reads its marker from the Machine workspace.
	process := callCLITool(t, client, "monitor_create", map[string]any{"cwd": "subdir", "command": "printf machine > marker", "wake": "none"})
	if process.IsError {
		t.Fatal(cliMCPText(t, process))
	}
	eventually(t, "Process writes to the Machine workspace", func() (bool, any) {
		data, err := os.ReadFile(filepath.Join(workspace, "subdir", "marker"))
		return err == nil && string(data) == "machine", err
	})
	const prompt = "Machine Monitor read the marker"
	result := callCLITool(t, client, "monitor_create", map[string]any{
		"delaySeconds": 300, "prompt": prompt, "command": `test "$(cat subdir/marker)" = machine && exit 10`,
	})
	var info session.MonitorInfo
	text := cliMCPText(t, result)
	if result.IsError || json.Unmarshal([]byte(text), &info) != nil || info.ID == "" {
		t.Fatalf("monitor_create: %s", text)
	}
	monitorID := strings.TrimPrefix(info.ID, "schedule-")
	if _, err := controlWriteDB(t, dir).ExecContext(t.Context(), "UPDATE monitors SET due_at = ? WHERE id = ?", time.Now().UnixMilli(), monitorID); err != nil {
		t.Fatal(err)
	}

	// Then the old grant stops working and the Monitor wakes the same CLI session.
	finishCLIMCP(t, release, d, turn)
	active.requireUnauthorized(t, active.URL, http.MethodPost)
	eventually(t, "Monitor wake", func() (bool, any) {
		data, _ := os.ReadFile(filepath.Join(workspace, "cli-prompts"))
		return strings.Contains(string(data), prompt), string(data)
	})
	if got := waitTaskFile(t, filepath.Join(workspace, "cli-session-id")); got != active.SessionID {
		t.Fatalf("monitor session = %q", got)
	}
	finishCLIMCP(t, release, d, "monitor:"+monitorID+":1")
}

func TestUserSyncsSkillsAndArtifactsToThePinnedCLIMachine(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("dex-agent cannot run as root")
	}
	dir := t.TempDir()
	d := startDex(t, dir, "")
	m := enrollMachine(t, d)
	exe := startCLIDexAgent(t, m, d.srv.URL)
	m.waitOnline(d, true)
	input := machineCLIInput(t, m)
	// The CLI can read a path immediately, before it finishes the prompt.
	fixture := strings.Replace(oarFixtureScript, `if [ -f cli-capture-mcp ] && [ -p cli-release ]; then read -r release < cli-release; fi`, `
      if [ -p cli-release ]; then
        while IFS= read -r file; do
          [ "$file" != release ] || break
          if [ -f "$file" ]; then cat "$file" > cli-skill-proof; else printf missing > cli-skill-proof; fi
        done < cli-release
      fi`, 1)
	writeFile(t, input["command"], fixture)
	saveMachineCLI(t, d, m, input)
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
	release := holdCLIMCP(t, workspace)
	id := newMachineCLISession(t, d, m.envID, "")
	turn := d.send(t, id, "Create a skill")
	client := connectCLIMCP(t, awaitCLIMCPFor(t, workspace, exe))

	// The Session and the provider use the same Machine.
	writeFile(t, filepath.Join(workspace, "report.txt"), "machine report")
	var published deliveredArtifact
	text := requireCLIToolText(t, client, "artifact_publish", map[string]any{"path": "report.txt"})
	if err := json.Unmarshal([]byte(text), &published); err != nil || published.ID == "" {
		t.Fatalf("artifact_publish: %s (%v)", text, err)
	}
	var attached struct {
		Path string `json:"path"`
	}
	text = requireCLIToolText(t, client, "artifact_get", map[string]any{"id": published.ID})
	if err := json.Unmarshal([]byte(text), &attached); err != nil || attached.Path == "" {
		t.Fatalf("artifact_get: %s (%v)", text, err)
	}
	if body, err := os.ReadFile(filepath.Join(workspace, attached.Path)); err != nil || string(body) != "machine report" {
		t.Fatalf("Machine copy: %q (%v)", body, err)
	}
	// The returned path opens from the CLI directory, and publishing it adds the next Version.
	writeFile(t, filepath.Join(workspace, attached.Path), "machine edit")
	text = requireCLIToolText(t, client, "artifact_publish", map[string]any{"path": attached.Path, "artifactId": published.ID})
	var next deliveredArtifact
	if err := json.Unmarshal([]byte(text), &next); err != nil || next.ID != published.ID || next.Version != 2 {
		t.Fatalf("artifact_publish of the copy: %s (%v)", text, err)
	}
	if _, body := readArtifactURL(t, d, next.URL); string(body) != "machine edit" {
		t.Fatalf("Version 2 = %q", body)
	}

	const rel = "cli-skill/SKILL.md"
	const key = "agent/" + rel
	const before = "---\nname: cli-skill\ndescription: A skill from CLI\n---\nVersion one.\n"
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
			data, err := os.ReadFile(filepath.Join(workspace, "cli-skill-proof"))
			return err == nil && string(data) == contents, string(data)
		})
	}
	verifyOnMachine(requireCLIToolText(t, client, "skill_write", map[string]any{"path": key, "content": before}), wantPath, before)
	verifyOnMachine(requireCLIToolText(t, client, "skill_edit", map[string]any{
		"path": key, "edits": []map[string]string{{"oldText": "Version one", "newText": "Version two"}},
	}), wantPath, after)
	listed := requireCLIToolText(t, client, "skill_list", map[string]any{})
	if !strings.Contains(listed, wantPath) {
		t.Fatalf("skill_list does not show the Machine path: %s", listed)
	}
	if text := requireCLIToolText(t, client, "skill_read", map[string]any{"path": key}); text != after {
		t.Fatalf("skill_read: %q", text)
	}
	repo := filepath.Join(dir, "agents", "default", ".agents", "skills")
	verifyCLINonTextRead(t, client, "skill_read", filepath.Join(repo, "cli-skill"), "agent/cli-skill/")
	if result := callCLITool(t, client, "skill_write", map[string]any{
		"path": "agent/cli-skill/.GiT/metadata", "content": "blocked",
	}); !result.IsError {
		t.Error("skill_write accepted a case variant of .git")
	}

	// A host Skill added after the lease opens is ready at its listed path.
	const lateRel = "late-skill/SKILL.md"
	late := strings.ReplaceAll(after, "cli-skill", "late-skill")
	if err := os.MkdirAll(filepath.Join(repo, "late-skill"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, lateRel), late)
	listed = requireCLIToolText(t, client, "skill_list", map[string]any{})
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
	finishCLIMCP(t, release, d, turn)
	assertCLIGitFile(t, repo, rel, after, fmt.Sprintf("Update skills from dex:default/chat/%d", id))

	if err := os.Remove(filepath.Join(workspace, "cli-mcp")); err != nil {
		t.Fatal(err)
	}
	turn = d.send(t, id, "Delete the skill")
	client = connectCLIMCP(t, awaitCLIMCPFor(t, workspace, exe))
	verifyOnMachine(requireCLIToolText(t, client, "skill_delete", map[string]any{"path": key}), wantPath, "missing")
	finishCLIMCP(t, release, d, turn)
}

func startCLIDexAgent(t *testing.T, m *machine, origin string) string {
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

package app_test

import (
	"encoding/json/v2"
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
	process := callAcpTool(t, client, "process_start", map[string]any{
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
	result := callAcpTool(t, client, "monitor_set", map[string]any{
		"delaySeconds": 300, "prompt": prompt, "checkCommand": `test "$(cat subdir/marker)" = machine && exit 10`,
	})
	var info session.MonitorInfo
	text := acpMCPText(t, result)
	if result.IsError || json.Unmarshal([]byte(text), &info) != nil || info.ID == "" {
		t.Fatalf("monitor_set: %s", text)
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

package app_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/automation"
	"github.com/vaayne/dex/internal/runner/runnertest"
)

type routineRunner struct {
	ID       string `json:"id"`
	RunnerID string `json:"runnerId"`
	Cwd      string `json:"cwd"`
}

// Given an SSH environment, when routines select environments, then each run uses only the
// selected environment, a removed one skips the run, and a reused session never changes machine.
func TestUserRunsAutomationsInSelectedRunners(t *testing.T) {
	sshFix := runnertest.NewFakeSSH(t)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), Home: t.TempDir(), SSHProgram: sshFix.SSHProgram})
	var remoteEnv apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "remote-box", "kind": "ssh", "config": map[string]any{"host": "remote.internal", "user": "dev"},
	}, &remoteEnv, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/settings/runners/"+remoteEnv.ID+"/test", nil, nil)
	d.setModel(t, "bash")
	const marker = `printf %s "${REMOTE_SSH_MARKER:-local}"`
	routine := func(name, runnerID string) map[string]any {
		return map[string]any{
			"name": name, "prompt": marker, "schedule": map[string]any{"kind": "daily", "time": "09:00"},
			"timeZone": "UTC", "session": "reuse", "enabled": true, "runnerId": runnerID,
		}
	}
	runIn := func(id string, want string) runInfo {
		t.Helper()
		run := d.runNow(t, id)
		if run.Status != "running" {
			t.Fatalf("run=%+v", run)
		}
		d.watch(t, run.SessionID).until(t, "routine answer "+want, answered(want))
		settledRoutine(t, d, id, run.ID)
		return run
	}

	// When a routine selects a missing environment, then it is refused.
	d.must(t, http.MethodPost, "/api/bots/default/automations", routine("Refused", "missing"), nil, http.StatusBadRequest)

	// When a routine selects remote-box, then its runs use the SSH host.
	body := routine("Remote", remoteEnv.ID)
	var remote routineRunner
	d.must(t, http.MethodPost, "/api/bots/default/automations", body, &remote, http.StatusCreated)
	if remote.RunnerID != remoteEnv.ID {
		t.Fatalf("routine=%+v", remote)
	}
	onRemote := runIn(remote.ID, "bash: ssh-fake-ok")

	// Then a routine that selects nothing runs on the bot's local environment.
	var local routineRunner
	d.must(t, http.MethodPost, "/api/bots/default/automations", routine("Local", ""), &local, http.StatusCreated)
	firstLocal := runIn(local.ID, "bash: local")

	d.watch(t, firstLocal.SessionID).until(t, "local run", answered("bash: local"))
	// When the reused routine moves to local and back, then each move starts a new session, and the
	// earlier sessions stay readable.
	body["runnerId"] = "local"
	d.must(t, http.MethodPut, "/api/bots/default/automations/"+remote.ID, body, nil)
	onLocal := runIn(remote.ID, "bash: local")
	body["runnerId"] = remoteEnv.ID
	d.must(t, http.MethodPut, "/api/bots/default/automations/"+remote.ID, body, nil)
	back := runIn(remote.ID, "bash: ssh-fake-ok")
	if onLocal.SessionID == onRemote.SessionID || back.SessionID == onRemote.SessionID || back.SessionID == onLocal.SessionID {
		t.Fatalf("sessions: remote=%d local=%d back=%d", onRemote.SessionID, onLocal.SessionID, back.SessionID)
	}
	d.watch(t, onRemote.SessionID).until(t, "old session history", answered("bash: ssh-fake-ok"))
	// A run in the same environment continues the same session.
	again := runIn(remote.ID, "bash: ssh-fake-ok")
	if again.SessionID != back.SessionID {
		t.Fatalf("same environment session=%d, want %d", again.SessionID, back.SessionID)
	}
	// When the last run has no stored environment, as a run from before the upgrade, then where it
	// ran is not known, and the next run starts a new session.
	if _, err := sessionDB(t, d).ExecContext(t.Context(), `UPDATE automation_runs SET runner_id = '', cwd = '' WHERE id = ?`, again.ID); err != nil {
		t.Fatal(err)
	}
	if fresh := runIn(remote.ID, "bash: ssh-fake-ok"); fresh.SessionID == back.SessionID {
		t.Fatalf("a run after an unknown binding reused session %d", fresh.SessionID)
	}

	// When the bot creates a routine in a session on remote-box, then the routine runs there too.
	sessionID := d.newSession(t).ID
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/default/sessions/%d/runner", sessionID), map[string]any{"runnerId": remoteEnv.ID}, nil)
	var created struct {
		RunnerID string `json:"runnerId"`
	}
	routineToolJSON(t, d, sessionID, "automation_create", map[string]any{"name": "From session", "prompt": marker, "schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC", "enabled": true, "session": "new"}, &created)
	if created.RunnerID != remoteEnv.ID {
		t.Fatalf("created routine=%+v", created)
	}

	// When the host of a routine's SSH environment is down, then the run is skipped with a reason
	// that names it, and no session starts.
	var deadEnv apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "dead-box", "kind": "ssh", "config": map[string]any{"host": "dead.internal", "user": "dev"},
	}, &deadEnv, http.StatusCreated)
	sshFix.Refuse(t, "dead.internal")
	var dead routineRunner
	d.must(t, http.MethodPost, "/api/bots/default/automations", routine("Dead", deadEnv.ID), &dead, http.StatusCreated)
	if run := d.runNow(t, dead.ID); run.Status != "skipped" || run.SessionID != 0 || !strings.Contains(run.Reason, "dead-box is unavailable") {
		t.Fatalf("run on a dead host=%+v", run)
	}
	// Then automation_run skips it the same way.
	var toolRun automation.ToolRun
	routineToolJSON(t, d, sessionID, "automation_run", map[string]any{"id": dead.ID}, &toolRun)
	if toolRun.Status != "skipped" || toolRun.SessionID != 0 || !strings.Contains(toolRun.Reason, "dead-box is unavailable") {
		t.Fatalf("automation_run on a dead host=%+v", toolRun)
	}

	// When the owner removes remote-box, then a run is skipped with a reason that names it, and
	// nothing runs on another machine.
	d.must(t, http.MethodDelete, "/api/settings/runners/"+remoteEnv.ID, nil, nil)
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"id": "other", "name": remoteEnv.ID, "kind": "ssh", "config": map[string]any{"host": "remote.internal", "user": "dev"},
	}, nil, http.StatusCreated)
	skipped := d.runNow(t, remote.ID)
	if skipped.Status != "skipped" || skipped.SessionID != 0 || !strings.Contains(skipped.Reason, remoteEnv.ID) {
		t.Fatalf("run after removal=%+v", skipped)
	}
	// Then the owner can still pause the routine without choosing another environment.
	body["enabled"] = false
	d.must(t, http.MethodPut, "/api/bots/default/automations/"+remote.ID, body, nil)
}

// Given an SSH Runner with its own home, when an Automation selects a workdir there, then Dex
// checks the path on that machine, not on the control host, through the API and the tools.
func TestUserSetsAutomationWorkdirOnSSHRunner(t *testing.T) {
	sshFix := runnertest.NewFakeSSH(t)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), Home: t.TempDir(), SSHProgram: sshFix.SSHProgram})
	var remoteEnv apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "remote-box", "kind": "ssh", "config": map[string]any{"host": "remote.internal", "user": "dev"},
	}, &remoteEnv, http.StatusCreated)
	workdir := filepath.Join(sshFix.RemoteHome, "repo")
	if err := os.MkdirAll(workdir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{
		"name": "Remote workdir", "prompt": "pwd", "schedule": map[string]any{"kind": "daily", "time": "09:00"},
		"timeZone": "UTC", "session": "reuse", "enabled": true, "runnerId": remoteEnv.ID, "cwd": "~/missing",
	}

	// When the path is missing on the Runner, then the API refuses it.
	d.must(t, http.MethodPost, "/api/bots/default/automations", body, nil, http.StatusBadRequest)

	// When "~" names the Runner's home, then the API stores the path on that machine, and the run
	// works there.
	body["cwd"] = "~/repo"
	var created routineRunner
	d.must(t, http.MethodPost, "/api/bots/default/automations", body, &created, http.StatusCreated)
	if created.Cwd != workdir || created.RunnerID != remoteEnv.ID {
		t.Fatalf("created=%+v, want cwd %s", created, workdir)
	}
	d.setModel(t, "bash")
	run := d.runNow(t, created.ID)
	d.watch(t, run.SessionID).until(t, "remote workdir cwd", answered("bash: "+workdir))
	settledRoutine(t, d, created.ID, run.ID)

	// When the owner pauses the Automation with its saved workdir, then Dex does not check the
	// workdir again, so a machine that is offline or changed cannot block the edit.
	if err := os.Remove(workdir); err != nil {
		t.Fatal(err)
	}
	body["cwd"], body["enabled"] = workdir, false
	d.must(t, http.MethodPut, "/api/bots/default/automations/"+created.ID, body, nil)
	if err := os.Mkdir(workdir, 0o700); err != nil {
		t.Fatal(err)
	}

	// When a Session tool sets a workdir on the Runner, then the tool checks it there too.
	sessionID := d.newSession(t).ID
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/default/sessions/%d/runner", sessionID), map[string]any{"runnerId": remoteEnv.ID}, nil)
	create := map[string]any{"name": "From tool", "prompt": "pwd", "schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC", "session": "new", "cwd": "~/missing"}
	if got := taskTool(t, d, sessionID, "automation_create", create); !strings.Contains(got, "directory is unavailable") {
		t.Fatalf("automation_create with a missing workdir: %s", got)
	}
	create["cwd"] = "~/repo"
	var fromTool routineRunner
	routineToolJSON(t, d, sessionID, "automation_create", create, &fromTool)
	if fromTool.Cwd != workdir || fromTool.RunnerID != remoteEnv.ID {
		t.Fatalf("tool routine=%+v, want cwd %s", fromTool, workdir)
	}
	var updated routineRunner
	routineToolJSON(t, d, sessionID, "automation_update", map[string]any{"id": fromTool.ID, "cwd": "~"}, &updated)
	if updated.Cwd != sshFix.RemoteHome {
		t.Fatalf("tool update=%+v, want cwd %s", updated, sshFix.RemoteHome)
	}
}

func TestUserReusesAutomationWithExplicitWorkdir(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	workdir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPut, "/api/bots/default", apiBot{Name: "Dex", Provider: "faux", ModelID: "bash"}, nil)
	const url = "/api/bots/default/automations"
	body := map[string]any{
		"name": "Reuse", "prompt": "pwd", "schedule": map[string]any{"kind": "daily", "time": "09:00"},
		"timeZone": "UTC", "session": "reuse", "enabled": true, "runnerId": "local",
	}
	var created routineRunner
	d.must(t, http.MethodPost, url, body, &created, http.StatusCreated)
	first := d.runNow(t, created.ID)
	settledRoutine(t, d, created.ID, first.ID)

	var reused int64
	for i, cwd := range []string{workdir, filepath.Dir(workdir), workdir} {
		prefix := fmt.Sprintf("run%d:", i)
		body["prompt"], body["cwd"] = "echo "+prefix+"$PWD", cwd
		d.must(t, http.MethodPut, url+"/"+created.ID, body, nil)
		run := d.runNow(t, created.ID)
		record := settledRoutine(t, d, created.ID, run.ID)
		if i > 0 && run.SessionID != reused {
			t.Fatalf("changed session from %d to %d on a cwd edit", reused, run.SessionID)
		}
		reused = run.SessionID
		want := cwd
		if record.Cwd != want {
			t.Fatalf("run cwd = %q, want %q", record.Cwd, want)
		}
		d.watch(t, run.SessionID).until(t, "pwd in "+record.Cwd, answered("bash: "+prefix+record.Cwd))
		t.Logf("session %d pwd matches recorded cwd %q", run.SessionID, record.Cwd)
	}
}

func TestUserKeepsOutboundAutomationCreationAfterUpgrade(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	conn := controlWriteDB(t, data)
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, os.DirFS("../db/migrations"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = provider.UpTo(t.Context(), 20261230035653); err != nil {
		t.Fatal(err)
	}
	m := &machine{t: t, envID: "legacy-runner", state: t.TempDir()}
	dir := filepath.Join(m.state, "workspace")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = conn.ExecContext(t.Context(), `
 INSERT INTO runners(id,name,kind,config,secret,created_at,updated_at,description) VALUES('legacy-runner','Laptop','runner','{}','',1,1,'');
 INSERT INTO bots(id,name,model_provider,model_id,created_at,runner_id,cwd) VALUES('default','Dex','faux','tool',1,'legacy-runner',?);
 INSERT INTO sessions(id,bot_id,channel_key,created_at) VALUES(41,'default','main',1);`, dir); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	d := startDex(t, data, "")
	conn = taskResultDB(t, data)
	status, token := m.pair(d, m.issue(d))
	if status != http.StatusOK {
		t.Fatal(status)
	}
	m.token = token
	t.Cleanup(m.disconnect)
	m.connect(d)
	for _, mode := range []string{"new", "reuse"} {
		body := map[string]any{"name": mode, "prompt": "pwd", "schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC", "session": mode, "enabled": false}
		var created automation.ToolInfo
		routineToolJSON(t, d, 41, "automation_create", body, &created)
		if created.RunnerID != m.envID || created.Cwd != dir {
			t.Fatal(created)
		}
		d.setModel(t, "bash")
		run := d.runNow(t, created.ID)
		if run.Status != "running" {
			t.Fatal(run)
		}
		d.watch(t, run.SessionID).until(t, "inherited directory", answered("bash: "+dir))
		settledRoutine(t, d, created.ID, run.ID)
		var machineID string
		if err := conn.QueryRowContext(t.Context(), "SELECT runner_id FROM automation_runs WHERE id=?", run.ID).Scan(&machineID); err != nil || machineID != m.envID {
			t.Fatal(machineID, err)
		}
		t.Logf("%s ran on %s in %s", mode, machineID, dir)
		for _, ref := range []string{m.envID, "Laptop"} {
			body["runnerId"] = ref
			if got := taskTool(t, d, 41, "automation_create", body); !strings.Contains(got, "select Local or an SSH Runner") {
				t.Fatal(got)
			}
			d.must(t, http.MethodPost, "/api/bots/default/automations", body, nil, http.StatusBadRequest)
		}
		delete(body, "runnerId")
		body["cwd"] = dir
		if got := taskTool(t, d, 41, "automation_create", body); !strings.Contains(got, "select Local or an SSH Runner") {
			t.Fatal(got)
		}
	}
}

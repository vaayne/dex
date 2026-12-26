package app_test

import (
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"uuid"

	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/runner/runnertest"
)

type apiSessionRunner struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Default bool   `json:"default"`
	Status  string `json:"status"`
}

type sessionRunnerSelection struct {
	ID       int64  `json:"id"`
	RunnerID string `json:"runnerId"`
}

// Given a local bot and saved SSH and E2B environments, when sessions select environments, then their
// command and file tools run only in the selected environment.
func TestUserRunsSessionsInSelectedRunners(t *testing.T) {
	const apiKey = "e2b_session_secret"
	sshFix := runnertest.NewFakeSSH(t)
	fake := runnertest.NewFakeE2B(t, apiKey)
	cfg := app.Config{DataDir: t.TempDir(), Home: t.TempDir(), SSHProgram: sshFix.SSHProgram, E2BAPIURL: fake.APIURL(), E2BEnvdURL: fake.EnvdURL()}
	d := startDexWith(t, cfg)
	writeFile(t, filepath.Join(cfg.DataDir, "agents", "default", "workspace", ".agents", "skills", "local-only", "SKILL.md"), "---\nname: local-only\ndescription: Local project skill\n---\n")
	saveVault(t, d, "default", "agent", "GITHUB_TOKEN", "github-test-vault-value")
	writeFile(t, filepath.Join(cfg.DataDir, ".agents", "skills", "dex-shared", "SKILL.md"), "---\nname: dex-shared\ndescription: Shared skill\n---\n")

	var remoteEnv, sandbox apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "remote-box", "kind": "ssh", "config": map[string]any{"host": "remote.internal", "user": "dev"},
	}, &remoteEnv, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/settings/runners/"+remoteEnv.ID+"/test", nil, nil)
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "sandbox-a", "kind": "e2b", "config": map[string]any{"template": "base", "timeoutSeconds": 300}, "secret": apiKey,
	}, &sandbox, http.StatusCreated)

	// Then the bot lists its own environment first, then the saved SSH and E2B environments.
	var listed struct {
		Runners []apiSessionRunner `json:"runners"`
	}
	status, raw := d.call(t, http.MethodGet, "/api/bots/default/runners", nil)
	if status != http.StatusOK || strings.Contains(raw, apiKey) {
		t.Fatalf("list environments: %d %s", status, raw)
	}
	d.must(t, http.MethodGet, "/api/bots/default/runners", nil, &listed)
	if len(listed.Runners) != 3 || listed.Runners[0].ID != "local" || !listed.Runners[0].Default ||
		listed.Runners[1] != (apiSessionRunner{ID: remoteEnv.ID, Name: "remote-box", Kind: "ssh", Status: "available"}) ||
		listed.Runners[2] != (apiSessionRunner{ID: sandbox.ID, Name: "sandbox-a", Kind: "e2b", Status: "available"}) {
		t.Fatalf("environments=%+v", listed.Runners)
	}

	// When a new session selects remote-box, then bash, write, and artifact publishing use the SSH host.
	d.setModel(t, "bash")
	remote := d.newSession(t).ID
	var selected sessionRunnerSelection
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/default/sessions/%d/runner", remote), map[string]any{"runnerId": remoteEnv.ID}, &selected)
	if selected.RunnerID != remoteEnv.ID {
		t.Fatalf("selected=%+v", selected)
	}
	if out := taskTurn(t, d, remote, `printf %s "${REMOTE_SSH_MARKER:-local}"`); out != "bash: ssh-fake-ok" {
		t.Fatalf("remote bash=%q", out)
	}
	assertVaultCommand(t, d, remote)
	if out := taskTool(t, d, remote, "write", map[string]any{"path": "report.md", "content": "# Remote\n"}); strings.HasPrefix(out, "tool error:") {
		t.Fatalf("remote write=%q", out)
	}
	delivered := deliverArtifact(t, d, remote, "report.md")
	if delivered.Name != "report.md" {
		t.Fatalf("delivered=%+v", delivered)
	}
	// And artifact_get stages a Version into the workspace of that host.
	var copied struct {
		Path string `json:"path"`
	}
	decodeTool(t, taskTool(t, d, remote, "artifact_get", map[string]any{"id": delivered.ID}), &copied)
	if out := taskTool(t, d, remote, "read", map[string]any{"path": copied.Path}); !strings.Contains(out, "# Remote") {
		t.Fatalf("remote copy %q = %q", copied.Path, out)
	}
	if _, body := readArtifact(t, d, "default", "report.md"); string(body) != "# Remote\n" {
		t.Fatalf("artifact=%q", body)
	}

	// Then a session that selects nothing still runs on the bot's local environment.
	d.setModel(t, "bash")
	local := d.newSession(t).ID
	if out := taskTurn(t, d, local, `printf %s "${REMOTE_SSH_MARKER:-local}"`); out != "bash: local" {
		t.Fatalf("local bash=%q", out)
	}

	// A started session keeps its environment. A missing environment is refused.
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/default/sessions/%d/runner", remote), map[string]any{"runnerId": ""}, nil, http.StatusConflict)
	fresh := d.newSession(t).ID
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/default/sessions/%d/runner", fresh), map[string]any{"runnerId": "missing"}, nil, http.StatusBadRequest)
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/default/sessions/%d/runner", fresh), map[string]any{"runnerId": sandbox.ID}, nil)
	if out := taskTurn(t, d, fresh, `printf '%s:%s:%s' "${REMOTE_E2B_MARKER:-local}" "${DEX_DATA_DIR:-unset}" "$PWD"`); !strings.Contains(out, "e2b-fake-ok:unset:") || !strings.HasSuffix(out, "/home/user/workspace") {
		t.Fatalf("sandbox bash=%q", out)
	}

	assertVaultCommand(t, d, fresh)
	// After the SSH Session publishes v2, the sandbox can still open exactly v1.
	taskTool(t, d, remote, "write", map[string]any{"path": "report.md", "content": "# Updated\n"})
	var updated deliveredArtifact
	taskToolJSON(t, d, remote, "artifact_publish", map[string]any{"path": "report.md", "artifactId": delivered.ID}, &updated)
	_, latest := readArtifactURL(t, d, updated.URL)
	if updated.ID != delivered.ID || delivered.Version != 1 || updated.Version != 2 || string(latest) != "# Updated\n" {
		t.Fatalf("update=%+v body=%q", updated, latest)
	}
	_, original := readArtifactURL(t, d, delivered.URL)
	decodeTool(t, taskTool(t, d, fresh, "artifact_get", map[string]any{"id": delivered.ID, "version": delivered.Version}), &copied)
	if out := taskTool(t, d, fresh, "read", map[string]any{"path": copied.Path}); string(original) != "# Remote\n" || out != "tool: "+strings.TrimSpace(string(original)) {
		t.Fatalf("sandbox copy %q = %q", copied.Path, out)
	}

	// Then skill discovery and synchronization use the sandbox, not the bot's local project.
	d.must(t, http.MethodPut, sessionPath(fresh, "settings"), map[string]string{"provider": "faux", "modelId": "section"}, nil)
	if out := taskTurn(t, d, fresh, "skills"); !strings.Contains(out, "/home/user/workspace/.dex/skills/dex/dex-shared/SKILL.md") || strings.Contains(out, "local-only") || strings.Contains(out, cfg.DataDir) {
		t.Fatalf("sandbox skills=%q", out)
	}
	d.must(t, http.MethodPut, sessionPath(fresh, "settings"), map[string]string{"provider": "faux", "modelId": "bash"}, nil)
	if out := taskTurn(t, d, fresh, `test -f .dex/skills/dex/dex-shared/SKILL.md && printf synced`); out != "bash: synced" {
		t.Fatalf("sandbox skill file=%q", out)
	}

	// When the bot lists environments, then it sees both environments without secrets.
	tool := taskTool(t, d, local, "runner_list", map[string]any{})
	if !strings.Contains(tool, remoteEnv.ID) || !strings.Contains(tool, sandbox.ID) || strings.Contains(tool, apiKey) {
		t.Fatalf("runner_list=%q", tool)
	}

	// When the local session creates a child on remote-box, then the child runs there.
	var child childRef
	toolJSON(t, callSessionTool(t, d, local, "session_new", map[string]any{"title": "Remote", "message": `printf %s "${REMOTE_SSH_MARKER:-local}"`, "provider": "faux", "modelId": "bash", "runnerId": remoteEnv.ID}), &child)
	results := waitResults(t, sessionDB(t, d), local, 1)
	if !strings.Contains(results[0].content, "ssh-fake-ok") {
		t.Fatalf("child result=%+v", results[0])
	}
	toolJSON(t, callSessionTool(t, d, local, "session_new", map[string]any{"title": "Sandbox", "message": `printf %s "$REMOTE_E2B_MARKER"`, "provider": "faux", "modelId": "bash", "runnerId": sandbox.ID}), &child)
	if results := waitResults(t, sessionDB(t, d), local, 2); !strings.Contains(results[1].content, "e2b-fake-ok") {
		t.Fatalf("sandbox child result=%+v", results[1])
	}
	if n := fake.Counts().Created; n != 1 {
		t.Fatalf("sessions of the same bot created %d sandboxes", n)
	}

	taskTurn(t, d, fresh, "echo protected > marker; cat marker")
	eventually(t, "idle sandbox", func() (bool, any) {
		var info sessionListItem
		d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d", fresh), nil, &info)
		return !info.Busy, info.Busy
	})
	assertSandboxProtected(t, d, fresh, remoteEnv.ID, false, fake)
	// After a restart the session still runs on remote-box.
	d.stop()
	if n := fake.Counts().Killed; n != 1 {
		t.Fatalf("closing the bot deleted %d override sandboxes", n)
	}
	d = startDexWith(t, cfg)
	d.setModel(t, "bash")
	if out := taskTurn(t, d, remote, `printf %s "${REMOTE_SSH_MARKER:-local}"`); out != "bash: ssh-fake-ok" {
		t.Fatalf("bash after restart=%q", out)
	}

	// When the owner deletes remote-box, then the session on it fails and never runs locally.
	d.must(t, http.MethodDelete, "/api/settings/runners/"+remoteEnv.ID, nil, nil)
	d.setModel(t, "bash")
	if out := taskTurn(t, d, remote, `printf %s "${REMOTE_SSH_MARKER:-local}"`); !strings.Contains(out, "was removed") || out == "bash: local" {
		t.Fatalf("bash after removal=%q", out)
	}
}

// Given a local session with a project, when the owner forks it to an SSH environment, then the fork
// keeps the history, starts in the SSH workspace, and tells the user and the bot that it moved.
func TestUserForksSessionToAnotherRunner(t *testing.T) {
	sshFix := runnertest.NewFakeSSH(t)
	fake := runnertest.NewFakeE2B(t, "e2b_fork_secret")
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), Home: t.TempDir(), SSHProgram: sshFix.SSHProgram, E2BAPIURL: fake.APIURL(), E2BEnvdURL: fake.EnvdURL()})
	var remoteEnv, sandbox apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "remote-box", "kind": "ssh", "config": map[string]any{"host": "remote.internal", "user": "dev"},
	}, &remoteEnv, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/settings/runners/"+remoteEnv.ID+"/test", nil, nil)
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "sandbox-f", "kind": "e2b", "config": map[string]any{"template": "base", "timeoutSeconds": 300}, "secret": "e2b_fork_secret",
	}, &sandbox, http.StatusCreated)
	const marker = `printf %s "${REMOTE_SSH_MARKER:-local}"`

	d.setModel(t, "bash")
	src := d.newSession(t).ID
	project := t.TempDir()
	d.must(t, http.MethodPut, projectURL(src), map[string]string{"cwd": project}, nil)
	if out := taskTurn(t, d, src, marker); out != "bash: local" {
		t.Fatalf("source bash=%q", out)
	}
	w := d.watch(t, src)
	w.until(t, "source answer", answered("bash: local"))
	entry := findItem(t, &w.tr, "assistant", "bash: local").EntryID

	// When the target is a missing environment, then the fork fails and creates no session.
	sessions := len(d.sessions(t))
	d.must(t, http.MethodPost, sessionPath(src, "fork"), map[string]any{"entryId": entry, "runnerId": "missing"}, nil, http.StatusBadRequest)
	if n := len(d.sessions(t)); n != sessions {
		t.Fatalf("refused forks created sessions: %d, want %d", n, sessions)
	}

	// When the owner forks to remote-box, then a retry returns the same session, and the same ID for
	// another environment is refused.
	var created, again struct {
		SessionID int64 `json:"sessionId"`
	}
	d.must(t, http.MethodPost, sessionPath(src, "fork"), map[string]any{"entryId": entry, "runnerId": sandbox.ID}, &created, http.StatusCreated)
	if out := taskTurn(t, d, created.SessionID, `printf %s "$REMOTE_E2B_MARKER"`); out != "bash: e2b-fake-ok" {
		t.Fatalf("sandbox fork bash=%q", out)
	}
	body := map[string]any{"id": uuid.NewV7().String(), "entryId": entry, "runnerId": remoteEnv.ID}
	d.must(t, http.MethodPost, sessionPath(src, "fork"), body, &created, http.StatusCreated)
	d.must(t, http.MethodPost, sessionPath(src, "fork"), body, &again, http.StatusCreated)
	if again.SessionID != created.SessionID {
		t.Fatalf("fork retry=%d, want %d", again.SessionID, created.SessionID)
	}
	d.must(t, http.MethodPost, sessionPath(src, "fork"), map[string]any{"id": body["id"], "entryId": entry, "runnerId": "local"}, nil, http.StatusConflict)

	// Then the fork selects remote-box, has no project, and shows the notice once after the history.
	var fork struct {
		forkInfo
		RunnerID string `json:"runnerId"`
	}
	d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d", created.SessionID), nil, &fork)
	if fork.RunnerID != remoteEnv.ID || fork.Cwd != "" || fork.ForkedFrom == nil || fork.ForkedFrom.ID != src {
		t.Fatalf("fork=%+v", fork)
	}
	notice := "This session moved from `local` to `remote-box`. Session history was kept. Files and background tasks were not moved. Check that the files you need exist before continuing."
	fw := d.watch(t, fork.ID)
	fw.until(t, "fork notice", func(tr *transcript) bool {
		last := lastItem(tr)
		return countKind(tr, "boundary") == 1 && last.Kind == "boundary" && last.Boundary == "runner" && last.Text == notice
	})

	// When the user sends in the fork, then the bot gets the notice before the new message.
	d.must(t, http.MethodPut, sessionPath(fork.ID, "settings"), map[string]string{"provider": "faux", "modelId": "context"}, nil)
	d.send(t, fork.ID, "where am I")
	want, err := json.Marshal([]string{marker, notice, "where am I"})
	if err != nil {
		t.Fatal(err)
	}
	fw.until(t, "fork answer", answered("context: "+string(want)))

	// Then the commands of the fork run on remote-box, and the source still runs locally.
	d.must(t, http.MethodPut, sessionPath(fork.ID, "settings"), map[string]string{"provider": "faux", "modelId": "bash"}, nil)
	if out := taskTurn(t, d, fork.ID, marker); out != "bash: ssh-fake-ok" {
		t.Fatalf("fork bash=%q", out)
	}
	assertProject(t, d, src, project)
	if out := taskTurn(t, d, src, marker); out != "bash: local" {
		t.Fatalf("source bash after fork=%q", out)
	}

	// When the owner forks to the environment that the session runs in, then nothing moves.
	d.must(t, http.MethodPost, sessionPath(src, "fork"), map[string]any{"entryId": entry, "runnerId": "local"}, &created, http.StatusCreated)
	same := d.watch(t, created.SessionID)
	same.until(t, "same environment fork", answered("bash: local"))
	if n := countKind(&same.tr, "boundary"); n != 0 {
		t.Fatalf("same environment fork has %d boundaries: %+v", n, same.tr.items)
	}
	assertProject(t, d, created.SessionID, project)

	// When the bot forks a child session to remote-box, then the forked child runs there.
	var child childRef
	toolJSON(t, callSessionTool(t, d, src, "session_new", map[string]any{"title": "Child", "message": marker, "provider": "faux", "modelId": "bash"}), &child)
	if results := waitResults(t, sessionDB(t, d), src, 1); !strings.Contains(results[0].content, "bash: local") {
		t.Fatalf("child result=%+v", results[0])
	}
	toolJSON(t, callSessionTool(t, d, src, "session_fork", map[string]any{"id": child.ID, "message": marker, "runnerId": remoteEnv.ID}), &child)
	if results := waitResults(t, sessionDB(t, d), src, 2); !strings.Contains(results[1].content, "ssh-fake-ok") {
		t.Fatalf("forked child result=%+v", results[1])
	}

	// When the owner deletes remote-box, then a fork moves the session on it back to local.
	fw.until(t, "fork remote answer", answered("bash: ssh-fake-ok"))
	remoteAnswer := findItem(t, &fw.tr, "assistant", "bash: ssh-fake-ok").EntryID
	d.must(t, http.MethodDelete, "/api/settings/runners/"+remoteEnv.ID, nil, nil)
	d.must(t, http.MethodPost, sessionPath(fork.ID, "fork"), map[string]any{"entryId": remoteAnswer, "runnerId": "local"}, &created, http.StatusCreated)
	rescued := d.watch(t, created.SessionID)
	rescued.until(t, "rescued notice", func(tr *transcript) bool {
		last := lastItem(tr)
		return last.Kind == "boundary" && last.Boundary == "runner" && strings.HasPrefix(last.Text, "This session moved from `"+remoteEnv.ID+"` to `local`.")
	})
	rescuedID := created.SessionID
	if out := taskTurn(t, d, rescuedID, marker); out != "bash: local" {
		t.Fatalf("rescued bash=%q", out)
	}

	// Then a retry of the first fork still returns its session, although remote-box is gone.
	d.must(t, http.MethodPost, sessionPath(src, "fork"), body, &again, http.StatusCreated)
	if again.SessionID != fork.ID {
		t.Fatalf("fork retry after removal=%d, want %d", again.SessionID, fork.ID)
	}

	// When the user forks the local session at an answer before its move notice, then the fork gets
	// its own notice, because that history last ran on remote-box.
	rescued.until(t, "rescued local answer", func(tr *transcript) bool {
		last := lastItem(tr)
		return countKind(tr, "boundary") == 2 && last.Kind == "assistant" && last.Text == "bash: local" && last.EntryID > 0
	})
	afterMove := lastItem(&rescued.tr).EntryID
	beforeMove := findItem(t, &rescued.tr, "assistant", "bash: ssh-fake-ok").EntryID
	d.must(t, http.MethodPost, sessionPath(rescuedID, "fork"), map[string]any{"entryId": beforeMove}, &created, http.StatusCreated)
	back := "This session moved from `" + remoteEnv.ID + "` to `local`. Session history was kept. Files and background tasks were not moved. Check that the files you need exist before continuing."
	second := d.watch(t, created.SessionID)
	second.until(t, "second fork notice", func(tr *transcript) bool {
		last := lastItem(tr)
		return countKind(tr, "boundary") == 2 && last.Kind == "boundary" && last.Boundary == "runner" && last.Text == back
	})
	d.must(t, http.MethodPut, sessionPath(created.SessionID, "settings"), map[string]string{"provider": "faux", "modelId": "context"}, nil)
	d.send(t, created.SessionID, "check")
	if want, err = json.Marshal([]string{marker, notice, "where am I", marker, back, "check"}); err != nil {
		t.Fatal(err)
	}
	second.until(t, "second fork answer", answered("context: "+string(want)))

	// When the user forks the local session after its move notice, then no notice is added.
	d.must(t, http.MethodPost, sessionPath(rescuedID, "fork"), map[string]any{"entryId": afterMove}, &created, http.StatusCreated)
	d.must(t, http.MethodPut, sessionPath(created.SessionID, "settings"), map[string]string{"provider": "faux", "modelId": "context"}, nil)
	d.send(t, created.SessionID, "check")
	if want, err = json.Marshal([]string{marker, notice, "where am I", marker, back, marker, "check"}); err != nil {
		t.Fatal(err)
	}
	d.watch(t, created.SessionID).until(t, "third fork answer", answered("context: "+string(want)))

	// When the user forks the local session before both notices, then the oldest one tells where the
	// history ran. That was local, so no notice is added.
	d.must(t, http.MethodPost, sessionPath(rescuedID, "fork"), map[string]any{"entryId": entry}, &created, http.StatusCreated)
	d.must(t, http.MethodPut, sessionPath(created.SessionID, "settings"), map[string]string{"provider": "faux", "modelId": "context"}, nil)
	d.send(t, created.SessionID, "check")
	if want, err = json.Marshal([]string{marker, "check"}); err != nil {
		t.Fatal(err)
	}
	d.watch(t, created.SessionID).until(t, "fourth fork answer", answered("context: "+string(want)))
}

// Given sessions that follow the bot's environment, when the owner changes that environment,
// then running background work blocks the change, and after it the sessions drop the old cwd.
// A session that selects local explicitly stays local.
func TestUserChangesBotRunnerForFollowingSessions(t *testing.T) {
	fake := runnertest.NewFakeE2B(t, "e2b_change_secret")
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), E2BAPIURL: fake.APIURL(), E2BEnvdURL: fake.EnvdURL()})
	var created apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "sandbox-b", "kind": "e2b", "config": map[string]any{"template": "base", "timeoutSeconds": 300}, "secret": "e2b_change_secret",
	}, &created, http.StatusCreated)

	sessionID := newParent(t, d)
	project := t.TempDir()
	if out := taskTool(t, d, sessionID, "session_update", map[string]any{"cwd": project}); strings.HasPrefix(out, "tool error:") {
		t.Fatalf("session_update=%q", out)
	}
	bg := bgStart(t, d, sessionID, map[string]any{"command": "sleep 30", "wake": "none"})
	routine := func(name, runnerID string) routineRunner {
		var r routineRunner
		d.must(t, http.MethodPost, "/api/bots/default/automations", map[string]any{
			"name": name, "prompt": "pwd", "schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC",
			"session": "reuse", "enabled": true, "cwd": project, "runnerId": runnerID,
		}, &r, http.StatusCreated)
		return r
	}
	following, pinnedRoutine := routine("Following", ""), routine("Pinned", "local")

	// When a background command runs in a following session, then the change fails.
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.Workdir.RunnerID = created.ID
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil, http.StatusConflict)

	pinned := d.newSession(t).ID
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/default/sessions/%d/runner", pinned), map[string]any{"runnerId": "local"}, nil)

	var stopped bgInfo
	toolJSON(t, callSessionTool(t, d, sessionID, "monitor_stop", map[string]any{"id": bg.ID}), &stopped)
	if stopped.State != "stopped" {
		t.Fatalf("monitor_stop returned %+v", stopped)
	}

	// When PiG has accepted input that has not started, then the change fails too.
	d.setModel(t, "bash")
	d.send(t, sessionID, "sleep 2")
	queued := d.send(t, sessionID, `printf %s "${REMOTE_E2B_MARKER:-local}"`)
	db := sessionDB(t, d)
	eventually(t, "admitted queued input", func() (bool, any) {
		var admitted sql.NullInt64
		err := db.QueryRowContext(t.Context(), "SELECT admitted_at FROM submissions WHERE id = ?", queued).Scan(&admitted)
		return err == nil && admitted.Valid, err
	})
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil, http.StatusConflict)

	// When the input settles, then the change succeeds and the session starts in the new workspace.
	eventually(t, "settled input", func() (bool, any) {
		var n int
		err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM submissions WHERE status = 'pending'").Scan(&n)
		return err == nil && n == 0, n
	})
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil)
	assertProject(t, d, sessionID, "")
	// A stale Follow bot preview cannot write to the new sandbox or clear an explicit Local selection.
	stale := map[string]string{"expectedRunnerId": "", "expectedEffectiveRunnerId": "local", "cwd": "/tmp"}
	before := fake.Counts().Created
	d.must(t, http.MethodPut, projectURL(sessionID), stale, nil, http.StatusConflict)
	d.must(t, http.MethodPut, sessionPath(pinned, "runner"), map[string]string{"runnerId": "", "expectedEffectiveRunnerId": "local", "cwd": "/tmp"}, nil, http.StatusConflict)
	stale["cwd"] = ""
	d.must(t, http.MethodPut, projectURL(pinned), stale, nil, http.StatusConflict)
	if fake.Counts().Created != before {
		t.Fatal("stale preview opened a sandbox")
	}
	assertProject(t, d, sessionID, "")
	// Then a routine that follows the bot drops its project, and a routine on local keeps it.
	for _, want := range []routineRunner{{ID: following.ID}, {ID: pinnedRoutine.ID, RunnerID: "local", Cwd: project}} {
		var got routineRunner
		d.must(t, http.MethodGet, "/api/bots/default/automations/"+want.ID, nil, &got)
		if got != want {
			t.Fatalf("routine after change=%+v, want %+v", got, want)
		}
	}
	d.setModel(t, "bash")
	if out := taskTurn(t, d, sessionID, `printf %s "${REMOTE_E2B_MARKER:-local}"`); out != "bash: e2b-fake-ok" {
		t.Fatalf("bash after change=%q", out)
	}
	// Then a session that selects local explicitly stays local.
	d.setModel(t, "bash")
	if out := taskTurn(t, d, pinned, `printf %s "${REMOTE_E2B_MARKER:-local}"`); out != "bash: local" {
		t.Fatalf("pinned bash after change=%q", out)
	}
}

// Given a bot whose default SSH host is down, when the host comes back, then a
// following session can use it without a settings change or a manual reload.
func TestUserRecoversBotDefaultRunnerAfterDialFailure(t *testing.T) {
	ssh := runnertest.NewFakeSSH(t)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), SSHProgram: ssh.SSHProgram})
	const host = "recovery.internal"
	var saved apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "Recovery SSH", "kind": "ssh", "config": map[string]any{"host": host, "user": "dev"},
	}, &saved, http.StatusCreated)
	ssh.Refuse(t, host)
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.Provider, bot.ModelID, bot.Workdir.RunnerID = "faux", "bash", saved.ID
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil)
	local := d.newSession(t).ID
	d.must(t, http.MethodPut, sessionPath(local, "runner"), map[string]string{"runnerId": "local"}, nil)
	const marker = `printf '%s' "${REMOTE_SSH_MARKER:-local}"`
	if got := taskTurn(t, d, local, marker); got != "bash: local" {
		t.Fatalf("explicit local with default unreachable: %q", got)
	}
	following := d.newSession(t).ID
	request := d.send(t, following, marker)
	w := d.watch(t, following)
	// The local session can run, but the following input must wait in Dex, not enter PiG.
	var admitted sql.NullInt64
	if err := sessionDB(t, d).QueryRowContext(t.Context(), "SELECT admitted_at FROM submissions WHERE id = ?", request).Scan(&admitted); err != nil || admitted.Valid {
		t.Fatalf("unreachable default must leave input pending: admitted=%+v err=%v", admitted, err)
	}
	ssh.Allow(t, host)
	w.until(t, "queued command runs on the recovered default SSH host", answered("bash: ssh-fake-ok"))
}

// Given a non-default E2B sandbox, when it serves short commands and then
// expires, then commands renew the lease and later work opens a fresh sandbox.
func TestUserRecoversAnExpiredSandboxOverride(t *testing.T) {
	fake := runnertest.NewFakeE2B(t, "test-e2b-lease-secret")
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), E2BAPIURL: fake.APIURL(), E2BEnvdURL: fake.EnvdURL()})
	var saved apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "Short lease", "kind": "e2b", "secret": "test-e2b-lease-secret", "config": map[string]any{"timeoutSeconds": 2},
	}, &saved, http.StatusCreated)
	d.setModel(t, "bash")
	session := d.newSession(t).ID
	d.must(t, http.MethodPut, sessionPath(session, "runner"), map[string]string{"runnerId": saved.ID}, nil)
	if got := taskTurn(t, d, session, `printf %s "$REMOTE_E2B_MARKER" > marker; cat marker`); got != "bash: e2b-fake-ok" {
		t.Fatalf("first sandbox command: %q", got)
	}
	eventually(t, "short commands renew the same sandbox", func() (bool, any) {
		got := taskTurn(t, d, session, `cat marker`)
		counts := fake.Counts()
		return got == "bash: e2b-fake-ok" && counts.Created == 1 && counts.Renewed+counts.Connected > 0, counts
	})

	fake.SimulateExpire("sbx-1")
	eventually(t, "a fresh sandbox on the same selected environment", func() (bool, any) {
		got := taskTurn(t, d, session, `test ! -e marker && printf '%s' "$REMOTE_E2B_MARKER"`)
		counts := fake.Counts()
		return got == "bash: e2b-fake-ok" && counts.Created == 2, fmt.Sprintf("%q %+v", got, counts)
	})
	d.stop()
	if counts := fake.Counts(); counts.Killed != 1 {
		t.Fatalf("closing Dex must delete the replacement sandbox: %+v", counts)
	}
}

func TestUserPairsBotModelWithRemoteWorkdir(t *testing.T) {
	// Given a local model and an SSH workdir.
	ssh := runnertest.NewFakeSSH(t)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), SSHProgram: ssh.SSHProgram})
	var remote apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{"name": "Remote", "kind": "ssh", "config": map[string]string{"host": "remote.internal", "user": "dev"}}, &remote, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/settings/runners/"+remote.ID+"/test", nil, nil)
	const url = "/api/bots/default"
	input := map[string]any{"name": "Dex", "provider": "faux", "modelId": "bash", "thinkingLevel": "high"}
	for _, w := range []botWorkdir{{RunnerID: "missing"}, {RunnerID: remote.ID, Path: filepath.Join(ssh.RemoteHome, "missing")}} {
		input["workdir"] = w
		d.must(t, http.MethodPut, url, input, nil, http.StatusBadRequest)
	}
	dir := filepath.Join(ssh.RemoteHome, "project")
	writeFile(t, filepath.Join(dir, "note"), "hello")
	work := botWorkdir{RunnerID: remote.ID, Path: dir}
	input["workdir"] = work
	d.must(t, http.MethodPut, url, input, nil)
	for _, partial := range []any{
		map[string]string{"path": t.TempDir()},
		map[string]string{"runnerId": remote.ID},
		map[string]string{}, nil,
		map[string]any{"runnerId": nil, "path": ""},
		map[string]any{"runnerId": remote.ID, "path": 1},
	} {
		input["workdir"] = partial
		d.must(t, http.MethodPut, url, input, nil, http.StatusBadRequest)
		var unchanged apiBot
		d.must(t, http.MethodGet, url, nil, &unchanged)
		if unchanged.Workdir != work {
			t.Fatal(unchanged.Workdir)
		}
	}
	// When a legacy client updates another field, it cannot move the directory.
	before := ssh.Invocations(t)
	delete(input, "workdir")
	delete(input, "thinkingLevel")
	input["runnerId"] = "local"
	d.must(t, http.MethodPut, url, input, nil)
	var saved apiBot
	d.must(t, http.MethodGet, url, nil, &saved)
	if saved.Workdir != work || saved.ThinkingLevel != "high" {
		t.Fatal(saved)
	}
	var child apiBot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Copy", "provider": "faux", "modelId": "echo"}, &child, http.StatusCreated)
	if child.Workdir != work || child.ThinkingLevel != "" || ssh.Invocations(t) != before {
		t.Fatal(child)
	}
	// Then Default survives a reload. The same Session uses each new directory.
	input["thinkingLevel"] = ""
	d.must(t, http.MethodPut, url, input, nil)
	d.must(t, http.MethodGet, url, nil, &saved)
	if saved.ThinkingLevel != "" {
		t.Fatal(saved)
	}
	id := d.newSession(t).ID
	const cmd = `printf "%s:%s" "$REMOTE_SSH_MARKER" "$PWD"`
	if got := taskTurn(t, d, id, cmd); got != "bash: ssh-fake-ok:"+dir {
		t.Fatal(got)
	}
	work.Path = ssh.RemoteHome
	input["workdir"] = work
	d.must(t, http.MethodPut, url, input, nil)
	if got := taskTurn(t, d, id, cmd); got != "bash: ssh-fake-ok:"+ssh.RemoteHome {
		t.Fatal(got)
	}
	id = d.newSession(t).ID
	d.must(t, http.MethodPut, fmt.Sprintf("%s/sessions/%d/runner", url, id), map[string]string{"runnerId": remote.ID}, nil)
	if got := taskTurn(t, d, id, cmd); !strings.HasPrefix(got, "bash: ssh-fake-ok:") || got == "bash: ssh-fake-ok:"+ssh.RemoteHome {
		t.Fatal(got)
	}
	input["workdir"] = botWorkdir{}
	d.must(t, http.MethodPut, url, input, nil)
	d.must(t, http.MethodGet, url, nil, &saved)
	if saved.Workdir != (botWorkdir{}) {
		t.Fatal(saved.Workdir)
	}
}

func TestUserSavesSessionLocation(t *testing.T) {
	t.Parallel()
	ssh := runnertest.NewFakeSSH(t)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), SSHProgram: ssh.SSHProgram})
	var remote apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{"name": "Remote", "kind": "ssh", "config": map[string]string{"host": "remote.internal", "user": "dev"}}, &remote, http.StatusCreated)
	d.setModel(t, "bash")
	id := d.newSession(t).ID
	dir := filepath.Join(ssh.RemoteHome, "project")
	writeFile(t, filepath.Join(dir, "note"), "hello")
	url := sessionPath(id, "runner")
	set := func(machine, path string, status int) {
		d.must(t, http.MethodPut, url, map[string]string{"runnerId": machine, "cwd": path}, nil, status)
	}
	set(remote.ID, dir, http.StatusOK)
	assertProject(t, d, id, dir)
	set("local", filepath.Join(t.TempDir(), "missing"), http.StatusBadRequest)
	assertProject(t, d, id, dir)
	if got := taskTurn(t, d, id, "cat note"); got != "bash: hello" {
		t.Fatal(got)
	}
	set("local", t.TempDir(), http.StatusConflict)
	assertProject(t, d, id, dir)
	eventually(t, "settled before Bot change", func() (bool, any) {
		var info sessionListItem
		d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d", id), nil, &info)
		return !info.Busy, info.Busy
	})
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.Workdir = botWorkdir{RunnerID: remote.ID, Path: dir}
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil)
	follow := d.newSession(t).ID
	if got := taskTurn(t, d, follow, "cat note"); got != "bash: hello" {
		t.Fatal(got)
	}
	explicit := d.newSession(t).ID
	d.must(t, http.MethodPut, sessionPath(explicit, "runner"), map[string]string{"runnerId": remote.ID}, nil)
	if got := taskTurn(t, d, explicit, "pwd"); got == "bash: "+dir || !strings.Contains(got, "workspace") {
		t.Fatal(got)
	}
}

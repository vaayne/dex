package app_test

import (
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"uuid"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner/outbound"
)

const cliSettingsPath = "/api/settings/providers/" + cliProviderID

func machineCLIInput(m *machine) map[string]string {
	return map[string]string{"api": "oar", "args": "demo", "runnerId": m.envID}
}

func configureMachineDexOAR(t *testing.T, m *machine, env map[string]string) {
	t.Helper()
	script := filepath.Join(m.state, "dexoar.mjs")
	if err := os.WriteFile(script, []byte(dexoarFixtureScript), 0o600); err != nil {
		t.Fatal(err)
	}
	binDir := writeDexOARNode(t, script, env)
	m.loginPath = binDir + string(os.PathListSeparator) + os.Getenv("PATH")
}

func saveMachineCLI(t *testing.T, d *dex, m *machine, input map[string]string) {
	t.Helper()
	var saved api.Provider
	d.must(t, http.MethodPut, cliSettingsPath, input, &saved)
	if saved.Error != nil || saved.RunnerId == nil || *saved.RunnerId != m.envID || !slices.Contains(d.models(t), cliProviderID+"/model-a") {
		var errText string
		if saved.Error != nil {
			errText = *saved.Error
		}
		t.Fatalf("Machine provider: %+v, error: %q", saved, errText)
	}
}

func machineCLI(t *testing.T) *dex {
	t.Helper()
	d := startDex(t, t.TempDir(), "")
	m := enrollMachine(t, d)
	configureMachineDexOAR(t, m, nil)
	m.connect(d)
	saveMachineCLI(t, d, m, machineCLIInput(m))
	return d
}

func newMachineCLISession(t *testing.T, d *dex, runnerID, workdir string) int64 {
	t.Helper()
	id := d.newSession(t).ID
	path := fmt.Sprintf("/api/bots/default/sessions/%d", id)
	if runnerID != "" {
		d.must(t, http.MethodPut, path+"/runner", map[string]string{"runnerId": runnerID}, nil)
	}
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": cliProviderID, "modelId": "default"}, nil)
	if workdir != "" {
		d.must(t, http.MethodPut, path+"/workdir", map[string]string{"cwd": workdir}, nil)
	}
	return id
}

func waitCLIFailure(t *testing.T, d *dex, id, reason string) {
	t.Helper()
	q := sqlc.New(sessionDB(t, d))
	eventually(t, "CLI failure: "+reason, func() (bool, any) {
		receipt, err := q.GetSubmission(t.Context(), id)
		return err == nil && receipt.Status == "unanswered" && receipt.Reason.String == reason, receipt
	})
}

func TestUserNeedsACLIBridgeForAnotherRunner(t *testing.T) {
	t.Parallel()
	// Given a Machine that supports CLI but has no Dex bridge.
	d := machineCLI(t)
	id := newMachineCLISession(t, d, "local", "")
	// When the user sends a message, the turn fails before the CLI receives a prompt.
	waitCLIFailure(t, d, d.send(t, id, "hello"), "This model needs the Dex MCP bridge to work on Runner local.")
	if _, err := os.Stat(filepath.Join(readCLIBinding(t, d, id).Cwd, "cli-prompts")); !os.IsNotExist(err) {
		t.Fatalf("unexpected CLI prompt file: %v", err)
	}
}

func bridgedCLIMachine(t *testing.T, d *dex) *machine {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("dex-agent cannot run as root")
	}
	m := enrollMachine(t, d)
	configureMachineDexOAR(t, m, nil)
	startCLIDexAgent(t, m, d.srv.URL)
	m.waitOnline(d, true)
	return m
}

func TestUserReceivesTelegramRepliesFromAnotherCLIRunner(t *testing.T) {
	t.Parallel()
	// Given a Telegram Session on Local and a CLI on a Machine.
	f := newFakeTelegram(t)
	d := startTelegram(t, f, t.TempDir(), 42)
	m := bridgedCLIMachine(t, d)
	saveMachineCLI(t, d, m, machineCLIInput(m))
	d.must(t, http.MethodPut, sessionPath(d.mainSession(t), "settings"), map[string]string{"provider": cliProviderID, "modelId": "default"}, nil)
	// When the user sends two messages, the same CLI session answers both.
	f.message(1, 42, 7, "first")
	if got := f.next(t).Text; !strings.HasPrefix(got, "new: first") {
		t.Fatalf("first reply: %q", got)
	}
	f.message(2, 42, 7, "second")
	if got := f.next(t).Text; !strings.HasPrefix(got, "loaded: second") {
		t.Fatalf("second reply: %q", got)
	}
}

func TestUserClearsASessionWhoseCLIModelIsOnAnotherRunner(t *testing.T) {
	t.Parallel()
	// Given a Session with an answered message that now selects a CLI model on a Machine.
	d := machineCLI(t)
	d.setModel(t, "echo")
	id := d.newSession(t).ID
	d.send(t, id, "old context")
	w := d.watch(t, id)
	w.until(t, "old answer", answered("echo: old context"))
	d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{"provider": cliProviderID, "modelId": "default"}, nil)

	// When the user clears the Session.
	d.clearMain(t, id, uuid.NewV7().String())

	// Then the reset runs and the context divider appears.
	w.until(t, "context divider", func(tr *transcript) bool {
		return slices.ContainsFunc(tr.items, func(it item) bool { return it.Kind == "boundary" })
	})
}

func TestUserCreatesAndMessagesAChildSessionOnAnotherCLIRunner(t *testing.T) {
	t.Parallel()
	// Given an API Session on Local and a CLI provider on a Machine.
	d := startDex(t, t.TempDir(), "")
	m := bridgedCLIMachine(t, d)
	saveMachineCLI(t, d, m, machineCLIInput(m))
	d.setModel(t, "echo")
	parent := newParent(t, d)
	// When the parent creates a CLI child and sends a follow-up.
	var child, ref childRef
	toolJSON(t, callSessionTool(t, d, parent, "session_new", map[string]any{"title": "Remote child", "message": "hi", "provider": cliProviderID, "modelId": "default"}), &child)
	id := child.conversation(t)
	w := d.watch(t, id)
	w.until(t, "first child answer", answeredWith("new: "))
	toolJSON(t, callSessionTool(t, d, parent, "session_send", map[string]any{"id": child.ID, "message": "again"}), &ref)
	// Then the same child resumes its CLI session.
	if ref.ID != child.ID {
		t.Fatalf("session_send returned %+v for %+v", ref, child)
	}
	w.until(t, "second child answer", answeredWith("loaded: "))
}

func TestUserNeedsAnOnlineWorkdirForLocalCLI(t *testing.T) {
	t.Parallel()
	// Given a local CLI that works in the Bot workspace on a Machine.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	registerCLIProvider(t, d)
	m := enrollMachine(t, d)
	m.connect(d)
	id := newMachineCLISession(t, d, m.envID, "")
	d.send(t, id, "first")
	d.watch(t, id).until(t, "reply from local CLI", answered("new: first"))
	d.waitSettled(t, id)
	cwd := readCLIBinding(t, d, id).Cwd
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(cwd) != filepath.Join(realDir, "agents", "default", "cli-sessions", fmt.Sprint(id)) {
		t.Fatalf("local CLI directory: %q", cwd)
	}
	// A tool called from the local CLI must reach the selected workdir Runner.
	release := holdCLIMCP(t, cwd)
	turn := d.send(t, id, "use the tool")
	grant := awaitCLIMCP(t, cwd)
	client := connectCLIMCP(t, grant)
	if prompt := cliSystemPrompt(t, cwd); !strings.Contains(prompt, "artifact_publish uses the Bot workspace.") || !strings.Contains(prompt, "CLI host directory") {
		t.Error("missing remote artifact root before first call")
	}
	requireCLIDirectText(t, client, "runner_write", map[string]any{"runnerId": m.envID, "path": "routed.txt", "content": "remote"})
	if data, err := os.ReadFile(filepath.Join(m.botWorkspace("default"), "routed.txt")); err != nil || string(data) != "remote" {
		t.Fatalf("workdir Runner got %q, %v", data, err)
	}
	writeFile(t, filepath.Join(cwd, "routed.txt"), "host")
	if got := requireCLIDirectText(t, client, "runner_read", map[string]any{"path": "routed.txt"}); !strings.Contains(got, "remote") {
		t.Fatalf("runner_read: %q", got)
	}
	var published deliveredArtifact
	text := requireCLIToolText(t, client, "artifact_publish", map[string]any{"path": "routed.txt"})
	if err := json.Unmarshal([]byte(text), &published); err != nil {
		t.Fatal(err)
	}
	if _, body := readArtifactURL(t, d, published.URL); string(body) != "remote" {
		t.Fatalf("published %q, want remote", body)
	}
	finishCLIMCP(t, release, d, turn)
	grant.requireUnauthorized(t, grant.URL, http.MethodPost)
	d.waitSettled(t, id)
	// When only the workdir goes offline, the next input waits before admission.
	m.disconnect()
	m.waitOnline(d, false)
	request := d.send(t, id, "offline")
	requireQueuedCLI(t, sessionDB(t, d), request)
	withdraw := d.send(t, id, "withdraw this")
	d.must(t, http.MethodPost, withdrawPath(id, withdraw), nil, nil)
	// Then the same input runs once when the workdir returns.
	m.connect(d)
	finishCLIMCP(t, release, d, request)
	if got := waitTaskFile(t, filepath.Join(cwd, "cli-prompts")); strings.Count(got, "offline\n") != 1 || strings.Contains(got, "withdraw this") {
		t.Fatalf("workdir reconnect prompts: %q", got)
	}
}

func requireQueuedCLI(t *testing.T, conn *sql.DB, request string) {
	t.Helper()
	q := sqlc.New(conn)
	r, err := q.GetSubmission(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if r.AdmittedAt.Valid {
		waitSettled(t, conn, request)
		r, err = q.GetSubmission(t.Context(), request)
	}
	claims := count(t, conn, `SELECT count(*) FROM cli_attempts WHERE submission_id = ?`, request)
	if err != nil || r.Status != "pending" || r.AdmittedAt.Valid || claims != 0 {
		t.Fatalf("want queued CLI input, got status=%s admitted=%t claims=%d reason=%q err=%v", r.Status, r.AdmittedAt.Valid, claims, r.Reason.String, err)
	}
}

func waitForOfflineCLIProvider(t *testing.T, d *dex, sid int64) {
	t.Helper()
	// The local workdir is online. Only the provider check can put the Session offline.
	eventually(t, "Session waiting for the CLI provider Runner", func() (bool, any) {
		var detail api.Session
		d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d", sid), nil, &detail)
		return detail.Activity != nil && detail.Activity.State == api.SessionActivityStateOffline, detail.Activity
	})
}

func TestUserQueuesTaskWhileCLIProviderRunnerIsOffline(t *testing.T) {
	t.Parallel()
	// Given a local workdir and a CLI provider on a disconnected Machine.
	d := startDex(t, t.TempDir(), "")
	m := enrollMachine(t, d)
	configureMachineDexOAR(t, m, nil)
	m.connect(d)
	saveMachineCLI(t, d, m, machineCLIInput(m))
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.Provider, bot.ModelID = cliProviderID, "default"
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil)
	m.disconnect()
	m.waitOnline(d, false)
	// When an assignment and a follow-up arrive, both keep their receipts.
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Reconnect delivery", "assigneeBotId": "default", "status": "in_progress"}, &task, http.StatusCreated)
	sid := *task.ResponsibleSessionId
	waitForOfflineCLIProvider(t, d, sid)
	for _, note := range []string{"First note", "Second note"} {
		d.must(t, http.MethodPost, "/api/tasks/"+task.Key+"/entries", map[string]string{"content": note}, nil, http.StatusCreated)
	}
	const followUp = "check the queue"
	follow := d.send(t, sid, followUp)
	conn := sessionDB(t, d)
	var wake string
	if err := conn.QueryRowContext(t.Context(), `SELECT id FROM submissions WHERE session_id = ? AND source = 'task'`, sid).Scan(&wake); err != nil {
		t.Fatal(err)
	}
	requireQueuedCLI(t, conn, wake)
	requireQueuedCLI(t, conn, follow)
	if got := count(t, conn, `SELECT count(*) FROM submissions WHERE session_id=? AND source='task' AND status='pending'`, sid); got != 1 {
		t.Fatalf("pending decisions = %d", got)
	}
	// Then the provider receives the original assignment and follow-up once.
	m.connectWithInfo(d, outbound.Ready{CLIHostKey: "test-machine", CLIMCPCommand: "dex-agent", CLIMCPURL: d.srv.URL + engine.CLIMCPPath})
	waitResultSubmission(t, conn, wake, "done")
	waitResultSubmission(t, conn, follow, "done")
	got := waitTaskFile(t, filepath.Join(readCLIBinding(t, d, sid).Cwd, "cli-prompts"))
	const assigned = `"reason":"assigned"`
	if strings.Count(got, assigned) != 1 || strings.Count(got, followUp) != 1 {
		t.Fatalf("provider reconnect prompts: %q", got)
	}
	if strings.Index(got, assigned) >= strings.Index(got, followUp) {
		t.Fatalf("expected assignment before follow-up: %q", got)
	}
}

func TestUserUsesAnOnlineGroupMemberWhileTheSelectedRunnerIsOffline(t *testing.T) {
	t.Parallel()
	// Given a remote primary and a local provider in one group.
	d := startDex(t, t.TempDir(), "")
	d.app.SetDexOARScript(writeTestDexOAR(t, dexoarFixtureScript))
	m := enrollMachine(t, d)
	configureMachineDexOAR(t, m, nil)
	m.connect(d)
	saveGroupProviders(t, d, m)
	setTestGroup(t, d, 95, "group-mini", cliProviderID)
	id := d.newSession(t).ID
	d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{"provider": "group-mini", "modelId": "default"}, nil)
	// When the selected provider goes offline, the local member can still run.
	m.disconnect()
	m.waitOnline(d, false)
	request := d.send(t, id, "use the local member")
	waitAnswer(t, d, request)
	if got := readCLIBinding(t, d, id).ProviderID; got != cliProviderID {
		t.Fatalf("expected local group member, got %s", got)
	}
}

func TestUserRecoversAfterOARDisconnect(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	m := enrollMachine(t, d)
	configureMachineDexOAR(t, m, nil)
	m.connect(d)
	saveMachineCLI(t, d, m, machineCLIInput(m))
	workdir := t.TempDir()
	id := newMachineCLISession(t, d, m.envID, workdir)
	holdCLIMCP(t, workdir)
	watch := d.watch(t, id)
	request := d.send(t, id, "interrupted")
	watch.until(t, "accepted CLI input", func(tr *transcript) bool { return tr.cliPhase == "waiting_model" })
	// An unrelated connection can close while this turn is still live.
	other := addMachine(t, d, "Other")
	status, token := other.pair(d, other.issue(d))
	if status != http.StatusOK {
		t.Fatalf("pair other runner: %d", status)
	}
	other.token = token
	other.connect(d)
	other.disconnect()
	other.waitOnline(d, false)
	q := sqlc.New(sessionDB(t, d))
	before, err := q.GetSubmission(t.Context(), request)
	if err != nil || before.Status != "pending" || before.SettledAt.Valid {
		t.Fatalf("live turn: %+v %v", before, err)
	}
	// A new connection cannot return the old result.
	m.disconnect()
	m.waitOnline(d, false)
	m.connect(d)
	waitCLIFailure(t, d, request, engine.CLIUnknownOutcome)
	d.waitSettled(t, id)
	d.must(t, http.MethodPost, sessionPath(id, "messages"), map[string]string{"id": request, "text": "interrupted"}, nil, http.StatusAccepted)
	d.waitSettled(t, id)
	if log := waitTaskFile(t, filepath.Join(workdir, "cli-prompts")); log != "interrupted\n" {
		t.Fatalf("replayed input: %q", log)
	}
	if err := os.Remove(filepath.Join(workdir, "cli-capture-mcp")); err != nil {
		t.Fatal(err)
	}
	next := d.send(t, id, "continue")
	d.waitSettled(t, id)
	r, err := q.GetSubmission(t.Context(), next)
	if err != nil || r.Status != "done" {
		t.Fatalf("next turn: %+v %v", r, err)
	}
	// A late success must not overwrite the original receipt.
	rows, err := q.FinishCliAttempt(t.Context(), sqlc.FinishCliAttemptParams{SubmissionID: request, Answer: sql.NullString{String: "late", Valid: true}})
	if err != nil || rows != 0 {
		t.Fatalf("late result updated %d rows: %v", rows, err)
	}
	old, err := q.GetSubmission(t.Context(), request)
	if err != nil || old.Status != "unanswered" || !old.SettledAt.Valid || old.Reason.String != engine.CLIUnknownOutcome {
		t.Fatalf("lost result: %+v %v", old, err)
	}
}

func TestUserResumesWhenRunnerDisconnectsBeforeCLIInput(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"reconnect", "restart", "stop", "revoke", "flap"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			d := startDex(t, dir, "")
			m := enrollMachine(t, d)
			configureMachineDexOAR(t, m, nil)
			// Hold session.open once. The server has claimed the input but has sent no prompt.
			script := strings.Replace(dexoarFixtureScript, `case "session.open": {`, `case "session.open": {
      const marker = path.join(p.cwd, "opening");
      if (!fs.existsSync(marker)) {
        writeText(marker, "waiting");
        return;
      }`, 1)
			if err := os.WriteFile(filepath.Join(m.state, "dexoar.mjs"), []byte(script), 0o600); err != nil {
				t.Fatal(err)
			}
			m.connect(d)
			saveMachineCLI(t, d, m, machineCLIInput(m))
			workdir := t.TempDir()
			id := newMachineCLISession(t, d, m.envID, workdir)
			request := d.send(t, id, "once")
			waitTaskFile(t, filepath.Join(workdir, "opening"))
			m.disconnect()
			m.waitOnline(d, false)
			conn := sessionDB(t, d)
			q := sqlc.New(conn)
			eventually(t, "wait for reconnect", func() (bool, any) {
				var detail api.Session
				d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d", id), nil, &detail)
				r, err := q.GetSubmission(t.Context(), request)
				if err != nil || r.Status != "pending" {
					t.Fatalf("status=%s admitted=%t reason=%q err=%v", r.Status, r.AdmittedAt.Valid, r.Reason.String, err)
				}
				return detail.Activity != nil && detail.Activity.State == "offline" && r.AdmittedAt.Valid, detail.Activity
			})
			if got, err := q.GetCliAttempt(t.Context(), request); err != nil || got.Unsent != 1 {
				t.Fatalf("unsent=%d err=%v", got.Unsent, err)
			}
			switch action {
			case "flap":
				if err := os.Remove(filepath.Join(workdir, "opening")); err != nil {
					t.Fatal(err)
				}
				m.connect(d)
				waitTaskFile(t, filepath.Join(workdir, "opening"))
				m.disconnect()
				m.waitOnline(d, false)
			case "restart":
				d.stop()
				d = startDex(t, dir, "")
				eventually(t, "startup probe sees the disconnected provider", func() (bool, any) {
					_, raw := d.call(t, http.MethodGet, "/api/settings", nil)
					return strings.Contains(raw, "Runner is offline"), "probe still pending"
				})
			case "stop":
				d.must(t, http.MethodPost, sessionPath(id, "abort"), nil, nil)
				waitResultSubmission(t, conn, request, "unanswered")
			case "revoke":
				d.must(t, http.MethodDelete, "/api/settings/runners/"+m.envID+"/pairing", nil, nil)
				status, token := m.pair(d, m.issue(d))
				if status != http.StatusOK {
					t.Fatalf("pair: %d", status)
				}
				m.token = token
			}
			m.connect(d)
			if action == "stop" || action == "revoke" {
				waitResultSubmission(t, conn, request, "unanswered")
				waitQuiet(t, conn)
				if _, err := os.Stat(filepath.Join(workdir, "cli-prompts")); !os.IsNotExist(err) {
					t.Fatalf("unexpected prompt file: %v", err)
				}
				return
			}
			waitResultSubmission(t, conn, request, "done")
			if got := waitTaskFile(t, filepath.Join(workdir, "cli-prompts")); got != "once\n" {
				t.Fatalf("prompts = %q", got)
			}
		})
	}
}

func TestUserRecoversChildAndMainWakeAfterProviderReconnect(t *testing.T) {
	t.Parallel()
	// Given a Parent and Main with local workdirs and the same remote CLI provider.
	d := startDex(t, t.TempDir(), "")
	m := enrollMachine(t, d)
	// Each session.input can contain multiple lines.
	const separator = "\x1e"
	configureMachineDexOAR(t, m, map[string]string{"FIXTURE_PROMPT_SEPARATOR": separator})
	m.connect(d)
	saveMachineCLI(t, d, m, machineCLIInput(m))
	main := d.mainSession(t)
	parent := newParent(t, d)
	gate := newGatedRun(t, "report")
	spawnChild(t, d, parent, "Reporter", gate.command, "bash")
	gate.waitStarted(t)
	d.awaitIdle(t, parent)
	d.setModel(t, "echo")
	for _, sid := range []int64{parent, main} {
		d.must(t, http.MethodPut, sessionPath(sid, "settings"), map[string]string{"provider": cliProviderID, "modelId": "default"}, nil)
	}
	// When the provider goes offline, a Child finishes and a Task stops.
	m.disconnect()
	m.waitOnline(d, false)
	gate.open()
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Wake Main", "assigneeBotId": "default", "status": "in_progress"}, &task, http.StatusCreated)
	conn := sessionDB(t, d)
	var result, wake string
	eventually(t, "child result and Main stopped wake", func() (bool, any) {
		e1 := conn.QueryRowContext(t.Context(), `SELECT id FROM submissions WHERE session_id=? AND source='child'`, parent).Scan(&result)
		e2 := conn.QueryRowContext(t.Context(), `SELECT id FROM submissions WHERE session_id=? AND source='wake' AND id LIKE 'task-attention:%:stopped:%'`, main).Scan(&wake)
		return e1 == nil && e2 == nil, []error{e1, e2}
	})
	inputs := []struct {
		name            string
		sid             int64
		request, follow string
	}{
		{name: "Child", sid: parent, request: result},
		{name: "Main", sid: main, request: wake},
	}
	for i := range inputs {
		input := &inputs[i]
		waitForOfflineCLIProvider(t, d, input.sid)
		input.follow = d.send(t, input.sid, "follow up after "+input.name)
		requireQueuedCLI(t, conn, input.request)
		requireQueuedCLI(t, conn, input.follow)
	}

	// Then each Session receives the original system input once, before its follow-up.
	m.connectWithInfo(d, outbound.Ready{CLIHostKey: "test-machine", CLIMCPCommand: "dex-agent", CLIMCPURL: d.srv.URL + engine.CLIMCPPath})
	waitQuiet(t, conn)
	for _, input := range inputs {
		t.Run(input.name, func(t *testing.T) {
			first := waitResultSubmission(t, conn, input.request, "done")
			second := waitResultSubmission(t, conn, input.follow, "done")
			answered := count(t, conn, `SELECT count(*) FROM cli_attempts WHERE submission_id IN (?, ?) AND answer IS NOT NULL`, input.request, input.follow)
			if answered != 2 {
				t.Fatalf("answered CLI receipts = %d, want 2", answered)
			}
			log := waitTaskFile(t, filepath.Join(readCLIBinding(t, d, input.sid).Cwd, "cli-prompts"))
			prompts := strings.Split(strings.TrimSuffix(log, separator), separator)
			if len(prompts) != 2 {
				t.Fatalf("Session %d received %d prompts, want 2", input.sid, len(prompts))
			}
			if first.content == "" || strings.Count(prompts[0], first.content) != 1 || prompts[1] != second.content {
				t.Fatalf("expected original input then follow-up, got %q", prompts)
			}
			t.Logf("Session %d received %d prompts in order for %s and %s", input.sid, len(prompts), input.request, input.follow)
		})
	}
}

func TestUserRecoversMonitorAndAutomationInOrderAfterRunnerReconnect(t *testing.T) {
	t.Parallel()
	// Given a Monitor and an Automation that both report to the same Session.
	d := startDex(t, t.TempDir(), "")
	m := enrollMachine(t, d)
	configureMachineDexOAR(t, m, nil)
	m.connect(d)
	saveMachineCLI(t, d, m, machineCLIInput(m))
	id := newParent(t, d)
	gate := newGatedRun(t, "monitor")
	bgStart(t, d, id, map[string]any{"command": gate.command, "wake": "exit"})
	gate.waitStarted(t)
	d.awaitIdle(t, id)
	d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{"provider": cliProviderID, "modelId": "default"}, nil)
	var routine automationInfo
	d.must(t, http.MethodPost, routinesPath, boundRoutine(id, "bound run"), &routine, http.StatusCreated)
	// When only the provider disconnects, both inputs stay in control storage.
	m.disconnect()
	m.waitOnline(d, false)
	conn := sessionDB(t, d)
	gate.open()
	var wake string
	eventually(t, "one Monitor wake", func() (bool, any) {
		wakes := bgWakes(t, conn, id)
		if len(wakes) != 1 {
			return false, len(wakes)
		}
		wake = wakes[0].id
		return true, wake
	})
	run := d.runNow(t, routine.ID)
	requireQueuedCLI(t, conn, wake)
	requireQueuedCLI(t, conn, run.ID)
	// Then the two original receipts settle in order under the same execution.
	m.connectWithInfo(d, outbound.Ready{CLIHostKey: "test-machine", CLIMCPCommand: "dex-agent", CLIMCPURL: d.srv.URL + engine.CLIMCPPath})
	waitResultSubmission(t, conn, wake, "done")
	waitResultSubmission(t, conn, run.ID, "done")
	if got := count(t, conn, `SELECT count(*) FROM cli_attempts a JOIN cli_attempts b ON a.rowid < b.rowid WHERE a.submission_id=? AND b.submission_id=? AND a.answer IS NOT NULL AND b.answer IS NOT NULL`, wake, run.ID); got != 1 {
		t.Fatalf("ordered CLI attempts = %d", got)
	}
}

package app_test

import (
	"database/sql"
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

func newMachineCLISession(t *testing.T, d *dex, runnerID, project string) int64 {
	t.Helper()
	id := d.newSession(t).ID
	path := fmt.Sprintf("/api/bots/default/sessions/%d", id)
	if runnerID != "" {
		d.must(t, http.MethodPut, path+"/runner", map[string]string{"runnerId": runnerID}, nil)
	}
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": cliProviderID, "modelId": "default"}, nil)
	if project != "" {
		d.must(t, http.MethodPut, path+"/project", map[string]string{"cwd": project}, nil)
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
	requireCLIDirectText(t, client, "runner_write", map[string]any{"runnerId": m.envID, "path": "routed.txt", "content": "remote"})
	if data, err := os.ReadFile(filepath.Join(m.botWorkspace("default"), "routed.txt")); err != nil || string(data) != "remote" {
		t.Fatalf("workdir Runner got %q, %v", data, err)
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
	follow := d.send(t, sid, "check the queue")
	conn := sessionDB(t, d)
	var wake string
	if err := conn.QueryRowContext(t.Context(), `SELECT id FROM submissions WHERE session_id = ? AND source = 'task'`, sid).Scan(&wake); err != nil {
		t.Fatal(err)
	}
	requireQueuedCLI(t, conn, wake)
	requireQueuedCLI(t, conn, follow)
	// Then the provider receives the original assignment and follow-up once.
	m.connectWithInfo(d, outbound.Ready{CLIHostKey: "test-machine", CLIMCPCommand: "dex-agent", CLIMCPURL: d.srv.URL + engine.CLIMCPPath})
	waitResultSubmission(t, conn, wake, "done")
	waitResultSubmission(t, conn, follow, "done")
	got := waitTaskFile(t, filepath.Join(readCLIBinding(t, d, sid).Cwd, "cli-prompts"))
	if strings.Count(got, `"reason":"assigned"`) != 1 || strings.Count(got, "check the queue") != 1 {
		t.Fatalf("provider reconnect prompts: %q", got)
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
	project := t.TempDir()
	id := newMachineCLISession(t, d, m.envID, project)
	holdCLIMCP(t, project)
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
	if log := waitTaskFile(t, filepath.Join(project, "cli-prompts")); log != "interrupted\n" {
		t.Fatalf("replayed input: %q", log)
	}
	if err := os.Remove(filepath.Join(project, "cli-capture-mcp")); err != nil {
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

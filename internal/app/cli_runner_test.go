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
	// When the Machine disconnects, the next turn fails before the prompt.
	m.disconnect()
	m.waitOnline(d, false)
	waitCLIFailure(t, d, d.send(t, id, "offline"), "Runner is offline")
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

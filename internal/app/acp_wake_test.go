package app_test

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/app"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/event"
	"github.com/recally-io/dex/internal/session"
	"github.com/recally-io/dex/internal/task"
)

func TestUserGetsProcessExitInTheSameAcpSession(t *testing.T) {
	t.Parallel()
	// Given an ACP turn open in project A, with a file that is absent from project B.
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	project, other := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(project, "note.txt"), "project A output\n")
	processGate := filepath.Join(project, "process-release")
	if err := syscall.Mkfifo(processGate, 0o600); err != nil {
		t.Fatal(err)
	}
	processRelease, err := os.OpenFile(processGate, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer processRelease.Close()
	release := holdAcpMCP(t, project)
	id := newMachineACPSession(t, d, "", project)
	first := d.send(t, id, "Start a process")
	active := awaitAcpMCP(t, project, "resume")
	client := connectAcpMCP(t, active)
	// When the CLI changes the session project but starts a process through the old grant.
	for _, step := range []struct {
		tool string
		args map[string]any
	}{
		{"set_project", map[string]any{"path": other}},
		{"monitor_create", map[string]any{"type": "process", "command": "read -r release < process-release && cat note.txt"}},
		{"set_project", map[string]any{"path": project}},
	} {
		result := callAcpTool(t, client, step.tool, step.args)
		if result.IsError {
			t.Fatalf("%s: %s", step.tool, acpMCPText(t, result))
		}
	}
	// End the process after restoring A, so the wake also selects A at admission.
	if _, err := processRelease.WriteString("release\n"); err != nil {
		t.Fatal(err)
	}
	conn := sessionDB(t, d)
	eventually(t, "a Process exit in the queue", func() (bool, any) {
		wakes := bgWakes(t, conn, id)
		return len(wakes) == 1, wakes
	})
	if got := readAcpInputs(t, project); len(got) != 1 {
		t.Fatalf("the wake did not wait for the active turn: %+v", got)
	}
	// Then the exit notification starts one turn on the same CLI session.
	finishAcpMCP(t, release, d, first)
	wakes := bgWakes(t, conn, id)
	entries := awaitAcpInputs(t, project, 2)
	if entries[1].session != active.SessionID || !strings.Contains(entries[1].text, "project A output") || !strings.Contains(entries[1].text, "background-result") {
		t.Fatalf("wake used the wrong session or result: %+v", entries)
	}
	finishAcpMCP(t, release, d, wakes[0].id)
	waitWakes(t, conn, id, 1)
}

func TestUserDelegatesFromAcpAndReceivesEachChildResult(t *testing.T) {
	t.Parallel()
	// Given a parent with a local ACP bridge and a different project for its children.
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	project, childProject := t.TempDir(), t.TempDir()
	release, releaseChild := holdAcpMCP(t, project), holdAcpMCP(t, childProject)
	parent := newMachineACPSession(t, d, "", project)
	first := d.send(t, parent, "Delegate work")
	parentGrant := awaitAcpMCP(t, project, "resume")
	setup := waitTaskFile(t, filepath.Join(project, "acp-mcp-resume"))
	for _, rule := range []string{"Respect Stop", "withdrawn inputs, then notify the user when permitted", "reroute a report because its parent is an Automation"} {
		if !strings.Contains(setup, rule) {
			t.Errorf("ACP system instructions lack event guidance %q", rule)
		}
	}
	client := connectAcpMCP(t, parentGrant)
	conn := sessionDB(t, d)

	// When the parent creates, continues, and forks the child through the bridge.
	spawn := func(tool string, args map[string]any) childRef {
		t.Helper()
		var child childRef
		r := callAcpTool(t, client, tool, args)
		text := acpMCPText(t, r)
		if r.IsError || json.Unmarshal([]byte(text), &child) != nil || child.ID == "" {
			t.Fatalf("%s: %s", tool, text)
		}
		return child
	}
	child := spawn("session_new", map[string]any{"title": "Child fixture", "message": "child first", "cwd": childProject})
	finishChild := func(ref childRef, totalPrompts, childTurns int) childTurnRow {
		t.Helper()
		awaitAcpInputs(t, childProject, totalPrompts)
		if _, err := releaseChild.WriteString("release\n"); err != nil {
			t.Fatal(err)
		}
		return waitDoneChildTurns(t, conn, ref.conversation(t), childTurns)[childTurns-1]
	}
	firstChild := finishChild(child, 1, 1)
	spawn("session_send", map[string]any{"id": child.ID, "message": "child next", "mode": "steer"})
	nextChild := finishChild(child, 2, 2)
	fork := spawn("session_fork", map[string]any{"id": child.ID, "message": "fork next"})
	forked := finishChild(fork, 3, 1)

	// Then the parent gets three distinct turns on the same CLI ID and no Outbox replies.
	finishAcpMCP(t, release, d, first)
	for i, turn := range []childTurnRow{firstChild, nextChild, forked} {
		wire := awaitAcpInputs(t, project, i+2)[i+1]
		result := resultBody(t, wire.text)
		wantChild := child.ID
		if i == 2 {
			wantChild = fork.ID
		}
		if wire.session != parentGrant.SessionID || result["session"] != wantChild || result["turn"] != turn.id || result["answer"] != turn.answer {
			t.Fatalf("result %d on %s: %+v", i, wire.session, result)
		}
		finishAcpMCP(t, release, d, "result:"+turn.id)
	}
	waitResults(t, conn, parent, 3)
	if n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE session_id = ?", parent); n != 0 {
		t.Fatalf("system results generated %d Outbox messages", n)
	}
}

func TestUserReceivesAcpMonitorWakeFromItsBoundProject(t *testing.T) {
	t.Parallel()
	// Given an active ACP grant in the only project that can pass a Monitor check.
	dir, other := t.TempDir(), t.TempDir()
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := startDexWith(t, app.Config{DataDir: dir, AutomationCheck: 100 * time.Millisecond})
	registerAcpProvider(t, d)
	writeFile(t, filepath.Join(project, "note.txt"), "private check output\n")
	release := holdAcpMCP(t, project)
	id := newMachineACPSession(t, d, "", project)
	first := d.send(t, id, "Set a Monitor")
	active := awaitAcpMCP(t, project, "resume")
	client := connectAcpMCP(t, active)
	check := map[string]any{"type": "check", "delaySeconds": 300, "prompt": "Monitor prompt fixture", "command": "cat note.txt && exit 10"}
	register := func(args map[string]any) string {
		t.Helper()
		r := callAcpTool(t, client, "monitor_create", args)
		var info session.MonitorInfo
		text := acpMCPText(t, r)
		if r.IsError || json.Unmarshal([]byte(text), &info) != nil || info.ID == "" {
			t.Fatalf("monitor_create: %s", text)
		}
		return strings.TrimPrefix(info.ID, "schedule-")
	}
	due := register(check)
	stale := register(map[string]any{"type": "check", "delaySeconds": 300, "prompt": "Stale target", "command": "touch stale-ran && exit 10"})
	move := func(path string) {
		t.Helper()
		result := callAcpTool(t, client, "set_project", map[string]any{"path": path})
		if result.IsError {
			t.Fatal(acpMCPText(t, result))
		}
	}
	move(other)
	if result := callAcpTool(t, client, "monitor_create", check); !result.IsError || !strings.Contains(acpMCPText(t, result), "target does not match this ACP turn") {
		t.Fatalf("monitor_create did not reject the new target: %s", acpMCPText(t, result))
	}
	move(project)
	conn := controlWriteDB(t, dir)
	fire := func(id string) {
		t.Helper()
		if _, err := conn.ExecContext(t.Context(), "UPDATE monitors SET due_at = ? WHERE id = ?", time.Now().UnixMilli(), id); err != nil {
			t.Fatal(err)
		}
	}
	// When the real scheduler runs the check, then the next ACP prompt has no raw check output.
	fire(due)
	finishAcpMCP(t, release, d, first)
	wire := awaitAcpInputs(t, project, 2)[1]
	if wire.session != active.SessionID || !strings.Contains(wire.text, "Monitor prompt fixture") || strings.Contains(wire.text, "private check output") {
		t.Fatalf("unexpected Monitor wake: %+v", wire)
	}
	finishAcpMCP(t, release, d, "monitor:"+due+":1")

	// A Monitor already bound to A does not run after the session moves to B.
	d.must(t, http.MethodPut, sessionPath(id, "project"), map[string]string{"cwd": other}, nil)
	fire(stale)
	q := sqlc.New(conn)
	eventually(t, "stale Monitor cancelled", func() (bool, any) {
		row, err := q.GetMonitor(t.Context(), stale)
		return err == nil && row.State == "cancelled", row
	})
	for _, path := range []string{project, other} {
		if _, err := os.Stat(filepath.Join(path, "stale-ran")); !os.IsNotExist(err) {
			t.Fatalf("stale check ran in %s: %v", path, err)
		}
	}
	if n := count(t, conn, "SELECT count(*) FROM submissions WHERE session_id = ? AND id LIKE 'monitor:%'", id); n != 1 {
		t.Fatalf("expected one Monitor wake, got %d", n)
	}
}

func TestUserGetsAnAcpReminderWhenTheSessionRunnerIsOffline(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dir, AutomationCheck: 100 * time.Millisecond})
	registerAcpProvider(t, d)
	machine := addMachine(t, d, "Offline Machine")
	workspace := filepath.Join(dir, "agents", "default", "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	release := holdAcpMCP(t, workspace)
	id := newMachineACPSession(t, d, machine.envID, "")
	first := d.send(t, id, "Set a reminder")
	client := connectAcpMCP(t, awaitAcpMCP(t, workspace, "resume"))
	for _, call := range []struct {
		name string
		args map[string]any
	}{
		{"monitor_create", map[string]any{"type": "process", "command": "printf process"}},
		{"monitor_create", map[string]any{"type": "check", "delaySeconds": 300, "prompt": "Check", "command": "printf check"}},
		{"set_project", map[string]any{"path": workspace}},
	} {
		result := callAcpTool(t, client, call.name, call.args)
		if !result.IsError || !strings.Contains(acpMCPText(t, result), "requires the CLI and Session to use the same Runner") {
			t.Fatalf("%s: %s", call.name, acpMCPText(t, result))
		}
	}
	result := callAcpTool(t, client, "monitor_create", map[string]any{"type": "reminder", "delaySeconds": 300, "prompt": "Reminder fixture"})
	var info session.MonitorInfo
	text := acpMCPText(t, result)
	if result.IsError || json.Unmarshal([]byte(text), &info) != nil || info.ID == "" {
		t.Fatalf("monitor_create: %s", text)
	}
	monitorID := strings.TrimPrefix(info.ID, "schedule-")
	if _, err := controlWriteDB(t, dir).ExecContext(t.Context(), "UPDATE monitors SET due_at = ? WHERE id = ?", time.Now().UnixMilli(), monitorID); err != nil {
		t.Fatal(err)
	}
	finishAcpMCP(t, release, d, first)
	if wake := awaitAcpInputs(t, workspace, 2)[1]; !strings.Contains(wake.text, "Reminder fixture") {
		t.Fatalf("unexpected reminder: %+v", wake)
	}
	finishAcpMCP(t, release, d, "monitor:"+monitorID+":1")
}

func TestUserGetsCoalescedBoardWakeAfterAcpFollowUp(t *testing.T) {
	t.Parallel()
	// Given Main is busy on an ACP turn.
	dir, project := t.TempDir(), t.TempDir()
	d := startDex(t, dir, "")
	registerAcpProvider(t, d)
	id := d.mainSession(t)
	d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{"provider": acpProviderID, "modelId": "default"}, nil)
	d.must(t, http.MethodPut, sessionPath(id, "project"), map[string]string{"cwd": project}, nil)
	release := holdAcpMCP(t, project)
	first := d.send(t, id, "Keep Main busy")
	active := awaitAcpMCP(t, project, "resume")

	// When two Board events arrive, a normal follow-up can pass the pending Board wake.
	conn := controlWriteDB(t, dir)
	events := event.New(conn, task.New(conn, nil))
	for i := range 2 {
		key := fmt.Sprintf("issue-%d", i)
		if _, err := events.Accept(t.Context(), event.Event{Namespace: "fixture", ReceiptKey: key, Type: "opened", Content: "external body must stay on Board", OccurredAt: 1,
			Objects: []event.Object{{Type: "issue", Key: key}}, TaskBotID: "default", Title: key, CreateTask: true}); err != nil {
			t.Fatal(err)
		}
	}
	follow := d.send(t, id, "Owner follow-up")
	q := sqlc.New(conn)
	wake, err := q.GetUnadmittedTaskWake(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	finishAcpMCP(t, release, d, first)
	wire := awaitAcpInputs(t, project, 2)[1]
	if wire.session != active.SessionID || wire.text != "Owner follow-up" {
		t.Fatalf("Board wake passed the owner: %+v", wire)
	}
	finishAcpMCP(t, release, d, follow)
	wire = awaitAcpInputs(t, project, 3)[2]
	if wire.session != active.SessionID || !strings.HasPrefix(wire.text, "Task wake: Read Task details") || !strings.Contains(wire.text, `"taskKey":"T-1"`) || !strings.Contains(wire.text, `"taskKey":"T-2"`) || strings.Contains(wire.text, "external body") {
		t.Fatalf("unexpected Board wake: %+v", wire)
	}
	finishAcpMCP(t, release, d, wake.ID)
}

func TestUserDoesNotReplayAnUnconfirmedAcpWake(t *testing.T) {
	t.Parallel()
	// Given a Process wake that reached ACP but did not receive a reply.
	dir, home, project := t.TempDir(), t.TempDir(), t.TempDir()
	d := startDexHome(t, app.Config{DataDir: dir}, home)
	registerAcpProvider(t, d)
	release := holdAcpMCP(t, project)
	id := newMachineACPSession(t, d, "", project)
	first := d.send(t, id, "Start an exit wake")
	active := awaitAcpMCP(t, project, "resume")
	if r := callAcpTool(t, connectAcpMCP(t, active), "monitor_create", map[string]any{"type": "process", "command": "printf 'wake fixture\\n'"}); r.IsError {
		t.Fatal(acpMCPText(t, r))
	}
	finishAcpMCP(t, release, d, first)
	before := awaitAcpInputs(t, project, 2)
	wake := bgWakes(t, sessionDB(t, d), id)[0].id
	if before[1].session != active.SessionID || !strings.Contains(before[1].text, "wake fixture") {
		t.Fatalf("Process wake did not reach the original CLI: %+v", before[1])
	}

	// When Dex restarts, then it preserves the unknown result and never sends that wake again.
	d.stop()
	d = startDexHome(t, app.Config{DataDir: dir}, home)
	waitACPFailure(t, d, wake, engine.AcpUnknownOutcome)
	next := d.send(t, id, "After restart")
	after := awaitAcpInputs(t, project, 3)
	if after[2].session != active.SessionID || after[2].text != "After restart" {
		t.Fatalf("new input did not resume without replaying the wake: %+v", after[2])
	}
	finishAcpMCP(t, release, d, next)
}

type acpInputOnWire struct{ session, text string }

func readAcpInputs(t *testing.T, project string) []acpInputOnWire {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(project, "acp-prompt-sessions"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var inputs []acpInputOnWire
	// The fixture writes each RPC prompt's JSON text on one line.
	lines, _, complete := strings.CutLast(string(data), "\n")
	if !complete {
		return nil
	}
	for line := range strings.SplitSeq(lines, "\n") {
		id, text, ok := strings.Cut(line, " ")
		var input string
		if !ok || json.Unmarshal([]byte(`"`+text+`"`), &input) != nil {
			t.Fatalf("invalid ACP wire log: %q", line)
		}
		inputs = append(inputs, acpInputOnWire{id, input})
	}
	return inputs
}

func awaitAcpInputs(t *testing.T, project string, n int) []acpInputOnWire {
	t.Helper()
	var got []acpInputOnWire
	eventually(t, "ACP prompt log", func() (bool, any) {
		got = readAcpInputs(t, project)
		return len(got) >= n, got
	})
	if len(got) != n {
		t.Fatalf("got %d ACP inputs, want %d", len(got), n)
	}
	return got
}

package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/vaayne/dex/harness/env/node"
	"github.com/vaayne/dex/internal/api"
	projectbot "github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/runner/outbound"
)

func TestUserTaskDeliveryRunsOneStartDecisionWhenTheRunnerReturns(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "context")
	// Given a bot on a paired runner that is not connected.
	machineID, token := pairTaskRunner(t, d)
	pinDeliveryRunner(t, d, "default", machineID)
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"assigneeBotId": "default", "title": "Resume after reconnect", "status": "in_progress"}, &task, http.StatusCreated)
	chat := *task.ResponsibleSessionId

	conn := taskResultDB(t, dir)
	pending := func() int {
		return count(t, conn, `SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'task' AND status = 'pending'`, chat)
	}
	if got := pending(); got != 1 {
		t.Fatalf("delivery must keep one pending start decision: %d", got)
	}
	// A pending Task wake can start a cold open. Wait so shutdown cannot interrupt Git init.
	eventually(t, "Delivery execution to initialize before restart", func() (bool, any) {
		var ready bool
		err := conn.QueryRowContext(t.Context(), `SELECT EXISTS (SELECT 1 FROM sessions
			WHERE id = ? AND execution_id IS NOT NULL)`, chat).Scan(&ready)
		return err == nil && ready, fmt.Sprintf("ready=%t err=%v", ready, err)
	})
	d.stop()
	d = startDex(t, dir, "")
	if got := pending(); got != 1 {
		t.Fatalf("restart must keep the pending decision: %d", got)
	}

	// While the Runner is offline, two Timeline entries join the original wake.
	imageBytes, fileBytes := pngImage(t), []byte("Runner feedback")
	image := d.mustUpload(t, "runner.png", imageBytes)
	file := d.mustUpload(t, "runner.txt", fileBytes)
	for _, a := range []attachment{image, file} {
		d.must(t, http.MethodPost, "/api/tasks/"+task.Key+"/entries", map[string]any{
			"attachments": []string{a.ID},
		}, nil, http.StatusCreated)
	}
	if got := pending(); got != 1 {
		t.Fatalf("offline feedback must join the pending wake: %d", got)
	}

	machineDir := connectTaskRunner(t, d, machineID, token)

	// Then Delivery settles the saved Task wake. Open the transcript after settlement so
	// this test does not depend on live events during the cold start.
	var wakeID string
	if err := conn.QueryRowContext(t.Context(), `SELECT s.id FROM submissions s JOIN task_inputs i ON i.submission_id = s.id WHERE s.source = 'task' AND instr(s.content, 'assigned') > 0`).Scan(&wakeID); err != nil {
		t.Fatal(err)
	}
	settled := waitResultSubmission(t, conn, wakeID, "done")
	for _, a := range []struct {
		file attachment
		body []byte
	}{{image, imageBytes}, {file, fileBytes}} {
		target := filepath.Join(machineDir, "workspaces", "default", "workspace", a.file.Path)
		got, err := os.ReadFile(target)
		if !bytes.Equal(got, a.body) || err != nil || !strings.Contains(settled.answer, target) {
			t.Fatalf("model Runner did not receive %s and its path: bytes=%d, error=%v, answer=%s", a.file.Name, len(got), err, settled.answer)
		}
	}
	if got := count(t, conn, `SELECT count(*) FROM submissions WHERE source = 'task' AND instr(content, 'assigned') > 0`); got != 1 {
		t.Fatalf("Delivery has %d Task wakes, want one", got)
	}
	w := d.watch(t, chat)
	w.until(t, "the settled transcript snapshot", func(tr *transcript) bool { return tr.snapshots > 0 })
	if !slices.ContainsFunc(w.tr.items, func(item item) bool {
		return item.Kind == "task_wake" && slices.Equal(item.Attachments, []attachment{image, file})
	}) {
		t.Fatalf("delivery wake omitted merged attachments: %+v", w.tr.items)
	}

	answers := 0
	for _, it := range w.tr.items {
		if it.Kind == "assistant" && strings.HasPrefix(it.Text, "context: ") && strings.Contains(it.Text, `\"reason\":\"assigned\"`) {
			answers++
		}
	}
	if answers != 1 {
		t.Fatalf("Delivery answered the Task wake %d times, want one: %+v", answers, w.tr.items)
	}
	t.Logf("artifact: delivery items=%+v", w.tr.items)
}

func pairTaskRunner(t *testing.T, d *dex) (string, string) {
	t.Helper()
	var machine apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]string{"name": "Runner", "kind": "runner"}, &machine, http.StatusCreated)
	var issued struct {
		Code string `json:"code"`
	}
	d.must(t, http.MethodPost, "/api/settings/runners/"+machine.ID+"/pairing", nil, &issued)
	pair, err := http.NewRequestWithContext(t.Context(), http.MethodPost, d.srv.URL+"/machine/"+machine.ID+"/pair", nil)
	if err != nil {
		t.Fatal(err)
	}
	pair.Header.Set("Authorization", "Bearer "+issued.Code)
	var enrolled struct {
		Token string `json:"token"`
	}
	paired, err := http.DefaultClient.Do(pair)
	if err != nil {
		t.Fatal(err)
	}
	err = json.NewDecoder(paired.Body).Decode(&enrolled)
	_ = paired.Body.Close()
	if err != nil || paired.StatusCode != http.StatusOK || enrolled.Token == "" {
		t.Fatalf("pairing: %d, %v", paired.StatusCode, err)
	}
	return machine.ID, enrolled.Token
}

func connectTaskRunner(t *testing.T, d *dex, machineID, token string) string {
	t.Helper()
	dialCtx, cancelDial := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancelDial()
	url := strings.Replace(d.srv.URL, "http://", "ws://", 1) + "/machine/" + machineID + "/connect"
	ws, res, err := websocket.Dial(dialCtx, url, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": []string{"Bearer " + token}}, Subprotocols: []string{outbound.Version}})
	if res != nil && res.Body != nil {
		_ = res.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	cancelDial()
	machineDir := t.TempDir()
	local := node.NewNodeExecutionEnv(node.ExecutionEnvOptions{Cwd: filepath.Join(machineDir, "agent")})
	if err := os.MkdirAll(local.Cwd(), 0o700); err != nil {
		t.Fatal(err)
	}
	runnerDone := make(chan error, 1)
	go func() { runnerDone <- outbound.Serve(t.Context(), ws, local) }()
	t.Cleanup(func() {
		_ = ws.CloseNow()
		if err := <-runnerDone; err != nil {
			t.Errorf("runner: %v", err)
		}
	})

	return machineDir
}

func TestUserDeliveryFetchesHistoricalTaskAttachmentAfterReassignment(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	machineID, token := pairTaskRunner(t, d)
	machineDir := connectTaskRunner(t, d, machineID, token)
	var bot apiBot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{
		"name": "Remote delivery", "provider": "faux", "modelId": "tool",
	}, &bot, http.StatusCreated)
	pinDeliveryRunner(t, d, bot.ID, machineID)

	var task api.TaskSummary
	var project projectbot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &project, 201)
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"projectId": project.ID, "title": "Historical file", "assigneeBotId": "default"}, &task, http.StatusCreated)
	path := "/api/tasks/" + task.Key
	body := []byte("owner feedback from the original Bot")
	file := d.mustUpload(t, "feedback.txt", body)
	unattached := d.mustUpload(t, "private.txt", []byte("not shared with the Task"))
	var posted api.TaskEntry
	d.must(t, http.MethodPost, path+"/entries", map[string]any{"attachments": []string{file.ID}}, &posted, http.StatusCreated)
	d.must(t, http.MethodPatch, path, map[string]string{"assigneeBotId": bot.ID, "status": "in_progress"}, &task)

	args := map[string]any{"id": task.Key, "attachment": map[string]any{"entryId": posted.Id, "id": file.ID}}
	send := func(sid int64, args map[string]any) string {
		t.Helper()
		return taskTurnForBot(t, d, bot.ID, sid, "task_read "+taskJSON(t, args))
	}
	var main sessionListItem
	d.must(t, http.MethodGet, "/api/bots/"+bot.ID+"/sessions/main", nil, &main)
	if got := send(main.ID, args); !strings.Contains(got, "requires the current Delivery Session") {
		t.Fatalf("Main may read the Task but must not copy its upload: %s", got)
	}
	sid := *task.ResponsibleSessionId
	bad := map[string]any{"id": task.Key, "attachment": map[string]any{"entryId": posted.Id, "id": unattached.ID}}
	if got := send(sid, bad); !strings.Contains(got, "attachment is not on this Owner entry") {
		t.Fatalf("Delivery could request an unrelated upload: %s", got)
	}
	var result struct {
		AttachmentPath string `json:"attachmentPath"`
	}
	got := send(sid, args)
	if err := json.Unmarshal([]byte(strings.TrimPrefix(got, "tool: ")), &result); err != nil || result.AttachmentPath == "" {
		t.Fatalf("Delivery could not fetch the historical attachment: %s, %v", got, err)
	}
	workspace := filepath.Join(machineDir, "workspaces", bot.ID, "workspace")
	copied, err := os.ReadFile(filepath.Join(workspace, result.AttachmentPath))
	if err != nil || !bytes.Equal(copied, body) {
		t.Fatalf("the historical file is unreadable on the Delivery Runner: %q, %v", copied, err)
	}
	var detail api.TaskDetail
	d.must(t, http.MethodGet, path, nil, &detail)
	if !slices.ContainsFunc(detail.Entries, func(e api.TaskEntry) bool {
		return e.Id == posted.Id && e.AttachmentBotId != nil && *e.AttachmentBotId == "default"
	}) {
		t.Fatalf("fetch changed the original attachment namespace: %+v", detail.Entries)
	}
}

// Select the Runner at creation, before the first delivery receipt can start.
func pinDeliveryRunner(t *testing.T, d *dex, botID, runnerID string) {
	t.Helper()
	conn := sessionDB(t, d)
	if _, err := conn.ExecContext(t.Context(), `CREATE TABLE test_delivery_runner(bot_id TEXT PRIMARY KEY,runner_id TEXT) STRICT;
CREATE TRIGGER test_delivery_location AFTER INSERT ON sessions WHEN NEW.bot_id IN (SELECT bot_id FROM test_delivery_runner)
BEGIN UPDATE sessions SET runner_id=(SELECT runner_id FROM test_delivery_runner WHERE bot_id=NEW.bot_id) WHERE id=NEW.id; END;`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), "INSERT INTO test_delivery_runner VALUES(?,?)", botID, runnerID); err != nil {
		t.Fatal(err)
	}
}

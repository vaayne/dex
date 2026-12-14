package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/durable/env/node"
	"github.com/coder/websocket"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/runner/outbound"
)

func TestUserTaskDeliveryRunsOneStartDecisionWhenTheRunnerReturns(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "context")
	// Given a bot on a paired runner that is not connected.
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
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.RunnerID = machine.ID
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil)
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"assigneeBotId": "default", "title": "Resume after reconnect", "status": "in_progress"}, &task, http.StatusCreated)
	chat := *task.ResponsibleSessionId

	conn := taskResultDB(t, dir)
	pending := func() int {
		return count(t, conn, `SELECT count(*) FROM submissions WHERE session_id = ? AND kind = 'task_wake' AND status = 'pending'`, chat)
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

	// And the runner connects.
	dialCtx, cancelDial := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancelDial()
	url := strings.Replace(d.srv.URL, "http://", "ws://", 1) + "/machine/" + machine.ID + "/connect"
	ws, res, err := websocket.Dial(dialCtx, url, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": []string{"Bearer " + enrolled.Token}}, Subprotocols: []string{outbound.Version}})
	if res != nil && res.Body != nil {
		_ = res.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	cancelDial()
	local := node.NewNodeExecutionEnv(node.NodeExecutionEnvOptions{Cwd: t.TempDir()})
	runnerDone := make(chan error, 1)
	go func() { runnerDone <- outbound.Serve(t.Context(), ws, local) }()
	defer func() {
		_ = ws.CloseNow()
		if err := <-runnerDone; err != nil {
			t.Errorf("runner: %v", err)
		}
	}()

	// Then Delivery settles the saved Task wake. Open the transcript after settlement so
	// this test does not depend on live events during the cold start.
	var wakeID string
	if err := conn.QueryRowContext(t.Context(), `SELECT s.id FROM submissions s JOIN task_inputs i ON i.submission_id = s.id WHERE s.kind = 'task_wake' AND instr(s.content, 'assigned') > 0`).Scan(&wakeID); err != nil {
		t.Fatal(err)
	}
	waitResultSubmission(t, conn, wakeID, "done")
	if got := count(t, conn, `SELECT count(*) FROM submissions WHERE kind = 'task_wake' AND instr(content, 'assigned') > 0`); got != 1 {
		t.Fatalf("Delivery has %d Task wakes, want one", got)
	}
	w := d.watch(t, chat)
	w.until(t, "the settled transcript snapshot", func(tr *transcript) bool { return tr.snapshots > 0 })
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

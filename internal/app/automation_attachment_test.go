package app_test

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func sseToolCall(w http.ResponseWriter, callID, name, arguments string) {
	w.Header().Set("Content-Type", "text/event-stream")
	args, _ := json.Marshal(arguments)
	_, _ = fmt.Fprint(w, `data: {"id":"fixture","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"`+callID+`","type":"function","function":{"name":"`+name+`","arguments":`+string(args)+`}}]},"finish_reason":null}]}`+"\n\n"+
		`data: {"id":"fixture","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
}

func sseAssistantText(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	encoded, _ := json.Marshal(text)
	_, _ = fmt.Fprint(w, `data: {"id":"fixture","choices":[{"index":0,"delta":{"role":"assistant","content":`+string(encoded)+`},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
}

func telegramTargetID(t *testing.T, d *dex) string {
	t.Helper()
	var targets struct {
		Targets []struct {
			ID string `json:"id"`
		} `json:"targets"`
	}
	d.must(t, http.MethodGet, "/api/bots/default/notification-targets", nil, &targets)
	if len(targets.Targets) != 1 {
		t.Fatalf("targets=%+v", targets)
	}
	return targets.Targets[0].ID
}

func TestAutomationChangedRunAttachesLatestArtifactVersionToTelegram(t *testing.T) {
	t.Parallel()
	// Given a Telegram bot, a reuse Automation, and a prior manual turn that published v1 of report.html.
	const v1HTML = "<html><body><h1>v1 manual</h1></body></html>"
	const v2HTML = "<html><body><h1>v2 automation brief</h1></body></html>"

	var phase atomic.Int32
	var step atomic.Int32
	var publishedArtifactID atomic.Value
	modelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		switch phase.Load() {
		case 0:
			// Initial automation run establishes the reused session without publishing.
			switch step.Add(1) {
			case 1:
				sseToolCall(w, "rep_init", "automation_report", `{"outcome":"unchanged","summary":"bootstrap session"}`)
			default:
				sseAssistantText(w, "bootstrapped")
			}
		case 1:
			// Manual turn in the reused session publishes v1 of report.html.
			switch step.Add(1) {
			case 1:
				sseToolCall(w, "find_v1", "tool_search", `{"query":"artifact_publish"}`)
			case 2:
				sseToolCall(w, "pub_v1", "artifact_publish", `{"path":"report.html"}`)
			default:
				sseAssistantText(w, "manual v1 published")
			}
		case 2:
			// Second automation run in the reused session publishes v2 of report.html and reports changed.
			switch step.Add(1) {
			case 1:
				sseToolCall(w, "find_v2", "tool_search", `{"query":"artifact_publish"}`)
			case 2:
				artID, _ := publishedArtifactID.Load().(string)
				sseToolCall(w, "pub_v2", "artifact_publish", fmt.Sprintf(`{"path":"report.html","artifactId":%q}`, artID))
			case 3:
				sseToolCall(w, "rep_v2", "automation_report", `{"outcome":"changed","summary":"HTML brief ready"}`)
			default:
				sseAssistantText(w, "Daily brief ready.")
			}
		default:
			sseAssistantText(w, "done")
		}
	}))
	defer modelSrv.Close()

	data := t.TempDir()
	tg := newFakeTelegram(t)
	d := startTelegram(t, tg, data, 42)
	d.must(t, http.MethodPut, "/api/settings/providers/auto-att", map[string]any{
		"api": "openai-completions", "baseUrl": modelSrv.URL + "/v1", "models": []string{"auto-att"},
	}, nil)
	d.must(t, http.MethodPut, "/api/bots/default", map[string]string{
		"name": "Dex", "provider": "auto-att", "modelId": "auto-att", "thinkingLevel": "off",
	}, nil)
	targetID := telegramTargetID(t, d)

	var routine struct {
		ID string `json:"id"`
	}
	d.must(t, http.MethodPost, "/api/bots/default/automations", map[string]any{
		"name":         "Brief",
		"prompt":       "Generate daily brief",
		"schedule":     map[string]any{"kind": "daily", "time": "09:00"},
		"timeZone":     "UTC",
		"session":      "reuse",
		"enabled":      true,
		"notification": map[string]any{"mode": "target", "targetId": targetID},
	}, &routine, http.StatusCreated)

	// Bootstrap the reuse session with an unchanged run.
	initRun := d.runNow(t, routine.ID)
	settledRoutine(t, d, routine.ID, initRun.ID)

	// Manual turn in the reused session publishes v1.
	telegramSource(t, data, "report.html", []byte(v1HTML))
	phase.Store(1)
	step.Store(0)
	d.send(t, initRun.SessionID, "publish v1")
	d.awaitIdle(t, initRun.SessionID)
	v1 := artifactNamed(t, d, "default", "report.html")
	if v1.Version != 1 {
		t.Fatalf("v1 = %+v, want version 1", v1)
	}
	publishedArtifactID.Store(v1.ID)

	// Update report.html and hold Telegram media delivery briefly so we can inspect outbox_files.artifact_version.
	telegramSource(t, data, "report.html", []byte(v2HTML))
	tg.failMedia.Store(true)
	phase.Store(2)
	step.Store(0)
	run := d.runNow(t, routine.ID)
	settledRoutine(t, d, routine.ID, run.ID)

	// Verify text message arrived first and both outbox rows + v2 snapshot were queued.
	textMsg := tg.next(t)
	if textMsg.ChatID != 42 || !strings.HasPrefix(textMsg.Text, "Brief: changed\n") {
		t.Fatalf("text delivery = %+v", textMsg)
	}
	_ = nextTelegramMedia(t, tg.mediaAttempts)

	conn := sessionDB(t, d)
	var textRow, fileRow int
	if err := conn.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM outbox_messages WHERE id = ?),
		(SELECT count(*) FROM outbox_messages WHERE id = ?)`,
		"automation:"+run.ID, "file:automation:"+run.ID).Scan(&textRow, &fileRow); err != nil {
		t.Fatal(err)
	}
	if textRow != 1 || fileRow != 1 {
		t.Fatalf("outbox rows text=%d file=%d, want 1 and 1", textRow, fileRow)
	}
	var snapArtID string
	var snapVersion int
	if err := conn.QueryRowContext(t.Context(), `SELECT artifact_id, artifact_version FROM outbox_files WHERE outbox_id = ?`,
		"file:automation:"+run.ID).Scan(&snapArtID, &snapVersion); err != nil {
		t.Fatal(err)
	}
	if snapArtID != v1.ID || snapVersion != 2 {
		t.Fatalf("outbox_files snapshot = (%q, v%d), want (%q, v2)", snapArtID, snapVersion, v1.ID)
	}

	// Release media delivery: Telegram receives sendDocument after sendMessage with caption == filename.
	tg.failMedia.Store(false)
	media := nextTelegramMedia(t, tg.mediaSent)
	if media.Method != "sendDocument" || media.Chat != "42" || media.Name != "report.html" || media.Caption != "report.html" || media.Body != v2HTML {
		t.Fatalf("media = %+v", media)
	}
	if textMsg.ID >= media.ID {
		t.Fatalf("expected sendMessage (id=%d) before sendDocument (id=%d)", textMsg.ID, media.ID)
	}
}

func TestAutomationAttachmentRulesForUnchangedMissingReportAndNoneMode(t *testing.T) {
	t.Parallel()
	var mode atomic.Int32 // 1=unchanged, 2=missing report, 3=changed (mode=none)
	var step atomic.Int32
	modelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		switch mode.Load() {
		case 1:
			switch step.Add(1) {
			case 1:
				sseToolCall(w, "find_u", "tool_search", `{"query":"artifact_publish"}`)
			case 2:
				sseToolCall(w, "pub_u", "artifact_publish", `{"path":"brief.html"}`)
			case 3:
				sseToolCall(w, "rep_u", "automation_report", `{"outcome":"unchanged","summary":"no change"}`)
			default:
				sseAssistantText(w, "unchanged done")
			}
		case 2:
			switch step.Add(1) {
			case 1:
				sseToolCall(w, "find_m", "tool_search", `{"query":"artifact_publish"}`)
			case 2:
				sseToolCall(w, "pub_m", "artifact_publish", `{"path":"brief.html"}`)
			default:
				sseAssistantText(w, "forgot automation_report")
			}
		case 3:
			switch step.Add(1) {
			case 1:
				sseToolCall(w, "find_n", "tool_search", `{"query":"artifact_publish"}`)
			case 2:
				sseToolCall(w, "pub_n", "artifact_publish", `{"path":"brief.html"}`)
			case 3:
				sseToolCall(w, "rep_n", "automation_report", `{"outcome":"changed","summary":"silent changed"}`)
			default:
				sseAssistantText(w, "silent done")
			}
		default:
			sseAssistantText(w, "done")
		}
	}))
	defer modelSrv.Close()

	data := t.TempDir()
	tg := newFakeTelegram(t)
	d := startTelegram(t, tg, data, 42)
	d.must(t, http.MethodPut, "/api/settings/providers/auto-rules", map[string]any{
		"api": "openai-completions", "baseUrl": modelSrv.URL + "/v1", "models": []string{"auto-rules"},
	}, nil)
	d.must(t, http.MethodPut, "/api/bots/default", map[string]string{
		"name": "Dex", "provider": "auto-rules", "modelId": "auto-rules", "thinkingLevel": "off",
	}, nil)
	targetID := telegramTargetID(t, d)
	telegramSource(t, data, "brief.html", []byte("<html>brief</html>"))
	conn := sessionDB(t, d)

	// 1. unchanged with published artifact -> 0 outbox rows.
	var rUnchanged struct {
		ID string `json:"id"`
	}
	d.must(t, http.MethodPost, "/api/bots/default/automations", map[string]any{
		"name": "Unchanged", "prompt": "check", "schedule": map[string]any{"kind": "daily", "time": "09:00"},
		"timeZone": "UTC", "session": "new", "enabled": true,
		"notification": map[string]any{"mode": "target", "targetId": targetID},
	}, &rUnchanged, http.StatusCreated)
	mode.Store(1)
	step.Store(0)
	runU := d.runNow(t, rUnchanged.ID)
	settledRoutine(t, d, rUnchanged.ID, runU.ID)
	if n := count(t, conn, `SELECT count(*) FROM outbox_messages WHERE id IN (?, ?)`, "automation:"+runU.ID, "file:automation:"+runU.ID); n != 0 {
		t.Fatalf("unchanged enqueued %d outbox rows, want 0", n)
	}

	// 2. missing automation_report with published artifact -> failure text alert only, no file row.
	var rMissing struct {
		ID string `json:"id"`
	}
	d.must(t, http.MethodPost, "/api/bots/default/automations", map[string]any{
		"name": "MissingReport", "prompt": "check", "schedule": map[string]any{"kind": "daily", "time": "09:00"},
		"timeZone": "UTC", "session": "new", "enabled": true,
		"notification": map[string]any{"mode": "target", "targetId": targetID},
	}, &rMissing, http.StatusCreated)
	mode.Store(2)
	step.Store(0)
	runM := d.runNow(t, rMissing.ID)
	settledRoutine(t, d, rMissing.ID, runM.ID)
	failMsg := tg.next(t)
	if !strings.HasPrefix(failMsg.Text, "MissingReport: failed\n") {
		t.Fatalf("failure alert = %+v", failMsg)
	}
	if n := count(t, conn, `SELECT count(*) FROM outbox_messages WHERE id = ?`, "file:automation:"+runM.ID); n != 0 {
		t.Fatalf("missing report enqueued %d file rows, want 0", n)
	}
	if n := count(t, conn, `SELECT count(*) FROM outbox_files WHERE outbox_id = ?`, "file:automation:"+runM.ID); n != 0 {
		t.Fatalf("missing report enqueued %d outbox_files, want 0", n)
	}

	// 3. notification.mode = none with published artifact + changed -> 0 outbox rows.
	var rNone struct {
		ID string `json:"id"`
	}
	d.must(t, http.MethodPost, "/api/bots/default/automations", map[string]any{
		"name": "Silent", "prompt": "check", "schedule": map[string]any{"kind": "daily", "time": "09:00"},
		"timeZone": "UTC", "session": "new", "enabled": true,
		"notification": map[string]any{"mode": "none"},
	}, &rNone, http.StatusCreated)
	mode.Store(3)
	step.Store(0)
	runN := d.runNow(t, rNone.ID)
	settledRoutine(t, d, rNone.ID, runN.ID)
	if n := count(t, conn, `SELECT count(*) FROM outbox_messages WHERE id IN (?, ?)`, "automation:"+runN.ID, "file:automation:"+runN.ID); n != 0 {
		t.Fatalf("mode=none enqueued %d outbox rows, want 0", n)
	}
	select {
	case extra := <-tg.mediaAttempts:
		t.Fatalf("unexpected Telegram media attempt: %+v", extra)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestAutomationDegradesToPlainTextWhenArtifactDeletedBeforeSettle(t *testing.T) {
	t.Parallel()
	// Given an Automation run whose Artifact is deleted before settlement.
	var step atomic.Int32
	deleted := make(chan struct{})
	artifactFound := make(chan string, 1)
	idPattern := regexp.MustCompile(`\\"id\\":\\"([^\\"]+)\\"`)
	modelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch step.Add(1) {
		case 1:
			sseToolCall(w, "find_del", "tool_search", `{"query":"artifact_publish"}`)
		case 2:
			sseToolCall(w, "pub_del", "artifact_publish", `{"path":"vanish.html"}`)
		case 3:
			body, _ := io.ReadAll(r.Body)
			if m := idPattern.FindSubmatch(body); m != nil {
				artifactFound <- string(m[1])
			} else {
				artifactFound <- ""
			}
			sseToolCall(w, "rep_del", "automation_report", `{"outcome":"changed","summary":"report published"}`)
		default:
			select {
			case <-deleted:
			case <-r.Context().Done():
				return
			}
			sseAssistantText(w, "Brief ready even if file vanished.")
		}
	}))
	defer modelSrv.Close()

	data := t.TempDir()
	tg := newFakeTelegram(t)
	d := startTelegram(t, tg, data, 42)
	d.must(t, http.MethodPut, "/api/settings/providers/auto-del", map[string]any{
		"api": "openai-completions", "baseUrl": modelSrv.URL + "/v1", "models": []string{"auto-del"},
	}, nil)
	d.must(t, http.MethodPut, "/api/bots/default", map[string]string{
		"name": "Dex", "provider": "auto-del", "modelId": "auto-del", "thinkingLevel": "off",
	}, nil)
	targetID := telegramTargetID(t, d)
	telegramSource(t, data, "vanish.html", []byte("<html>vanish</html>"))

	var routine struct {
		ID string `json:"id"`
	}
	d.must(t, http.MethodPost, "/api/bots/default/automations", map[string]any{
		"name": "Degrade", "prompt": "check", "schedule": map[string]any{"kind": "daily", "time": "09:00"},
		"timeZone": "UTC", "session": "new", "enabled": true,
		"notification": map[string]any{"mode": "target", "targetId": targetID},
	}, &routine, http.StatusCreated)

	run := d.runNow(t, routine.ID)
	var artID string
	select {
	case artID = <-artifactFound:
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for artifact_publish result")
	}
	if artID == "" {
		t.Fatal("could not extract published artifact ID from tool result")
	}
	// Delete the Artifact before the final assistant response triggers settlement.
	d.must(t, http.MethodDelete, artifactPath(artID), nil, nil)
	close(deleted)

	settledRoutine(t, d, routine.ID, run.ID)
	msg := tg.next(t)
	if msg.ChatID != 42 || !strings.HasPrefix(msg.Text, "Degrade: changed\n") {
		t.Fatalf("degraded text delivery = %+v", msg)
	}
	conn := sessionDB(t, d)
	if n := count(t, conn, `SELECT count(*) FROM outbox_messages WHERE id = ?`, "file:automation:"+run.ID); n != 0 {
		t.Fatalf("degraded run enqueued %d file rows, want 0", n)
	}
	select {
	case extra := <-tg.mediaAttempts:
		t.Fatalf("unexpected Telegram media attempt after deletion: %+v", extra)
	case <-time.After(100 * time.Millisecond):
	}
}

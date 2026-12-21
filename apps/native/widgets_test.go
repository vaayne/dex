package main

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/widget"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/engine"
)

func TestUserSeesWorkspaceStatusAndActivity(t *testing.T) {
	// The widget test host is process-wide.
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return core.View{} }, nsgotest.Widgets(true), nsgotest.LiveActivities(true))
	priorLegacy, err := widget.StartActivity(statusActivityKind, widget.ActivityContent{Title: "Before relaunch"})
	if err != nil {
		t.Fatal(err)
	}
	orphan, err := widget.StartActivity(mainActivityKind("orphan"), widget.ActivityContent{Title: "Orphan"})
	if err != nil {
		t.Fatal(err)
	}
	const target = "https://dex.example"
	host := workspaceHost{target: target, status: startNativeStatus()}
	if got := app.LiveActivities(); len(got) != 2 || got[0].End != nil || got[1].End != nil {
		t.Fatalf("launch ended prior activities: %+v", got)
	}

	// Non-main sessions update the dex_status widget without starting Live Activities.
	host.status.updateWidget(target, workspaceStatus{Working: 2, Attention: 1, Title: "Build docs", Route: "/b/default/s/42"})
	entries := app.Widgets()["dex_status"]
	if len(entries) != 1 || len(entries[0].Families) != 4 || entries[0].URL != statusLink(target, "/b/default/s/42") {
		t.Fatalf("widget entry = %+v", entries)
	}

	now := time.Unix(1_700_000_000, 0)
	since := now.Add(-35 * time.Second).UnixMilli()
	stale := now.Add(2 * time.Minute).UnixMilli()

	// Empty initial sync of active mains adopts legacy for default and dismisses orphan.
	// Already-done and already-failed sessions must not start Live Activities.
	host.status.syncMainActivities(target, []mainActivityInput{
		{
			BotID:     "default",
			BotName:   "Dex",
			SessionID: 1,
			State:     api.BoardAttentionSessionStateRunning,
			Busy:      true,
			Since:     since,
			StalledAt: stale,
			Transcript: mainTranscriptSummary{
				runTarget:     "run-1",
				phase:         mainPhaseTool,
				toolName:      "read_file",
				promptPreview: "Check release notes",
			},
		},
		{
			BotID:     "coder",
			BotName:   "Coder",
			SessionID: 5,
			State:     api.BoardAttentionSessionStateRunning,
			Busy:      true,
			Since:     since,
		},
		{
			BotID:     "donebot",
			BotName:   "Done Bot",
			SessionID: 8,
			State:     api.BoardAttentionSessionStateDone,
		},
		{
			BotID:     "failbot",
			BotName:   "Fail Bot",
			SessionID: 9,
			State:     api.BoardAttentionSessionStateFailed,
		},
	}, now)

	records := app.LiveActivities()
	if len(records) != 3 {
		t.Fatalf("expected legacy + orphan + coder (no done/failed): %d records: %+v", len(records), records)
	}
	byID := map[string]nsgotest.ActivityRecord{}
	for _, r := range records {
		byID[r.Activity.ID()] = r
	}
	if rec := byID[orphan.ID()]; rec.End == nil || rec.End.Dismissal != widget.DismissNow {
		t.Fatalf("orphan activity was not dismissed immediately: %+v", rec)
	}
	defaultRec := byID[priorLegacy.ID()]
	if defaultRec.End != nil || len(defaultRec.Changes) != 2 {
		t.Fatalf("legacy activity was not adopted for default: %+v", defaultRec)
	}
	runningContent := defaultRec.Changes[1].Content
	if runningContent.Title != "Dex" || runningContent.Status != "Working" ||
		!strings.Contains(runningContent.Body, "read_file") ||
		!runningContent.Timer.Equal(time.UnixMilli(since)) ||
		!runningContent.Stale.Equal(time.UnixMilli(stale)) ||
		runningContent.URL != statusLink(target, "/b/default") ||
		len(runningContent.Actions) != 1 || runningContent.Actions[0].Title != "Stop" {
		t.Fatalf("unexpected running content: %+v", runningContent)
	}

	// Transition default to attention with a question -> fires Alert and shows option actions.
	q := &api.BoardAttentionQuestion{
		Id:      "q-1",
		Text:    "Deploy v0.30.0?",
		Options: []string{"Approve", "Deny"},
	}
	host.status.syncMainActivities(target, []mainActivityInput{
		{
			BotID:     "default",
			BotName:   "Dex",
			SessionID: 1,
			State:     api.BoardAttentionSessionStateAttention,
			Question:  q,
		},
		{
			BotID:     "coder",
			BotName:   "Coder",
			SessionID: 5,
			State:     api.BoardAttentionSessionStateFailed,
			Transcript: mainTranscriptSummary{
				failure: "model timeout",
			},
		},
	}, now.Add(10*time.Second))

	records = app.LiveActivities()
	byID = map[string]nsgotest.ActivityRecord{}
	for _, r := range records {
		byID[r.Activity.ID()] = r
	}
	defaultRec = byID[priorLegacy.ID()]
	last := defaultRec.Changes[len(defaultRec.Changes)-1]
	if !last.Alert || last.AlertTitle != "Dex" || last.AlertBody != "Deploy v0.30.0?" {
		t.Fatalf("expected alert for new question, got %+v", last)
	}
	if !last.Content.Timer.IsZero() || last.Content.Status != "Reply" || len(last.Content.Actions) != 2 ||
		last.Content.Actions[0].Title != "Approve" || last.Content.Actions[1].Title != "Deny" {
		t.Fatalf("unexpected attention content: %+v", last.Content)
	}
	var coderRec nsgotest.ActivityRecord
	for _, r := range records {
		if r.Activity.Kind() == mainActivityKind("coder") {
			coderRec = r
		}
	}
	if coderRec.End == nil || coderRec.End.Dismissal != widget.DismissAt(now.Add(10*time.Second).Add(failedActivityDismissAfter)) {
		t.Fatalf("failed activity dismissal = %+v", coderRec.End)
	}
	if coderRec.End.Final == nil || coderRec.End.Final.Status != "Failed" || !strings.Contains(coderRec.End.Final.Body, "model timeout") {
		t.Fatalf("failed activity final content = %+v", coderRec.End.Final)
	}

	// Default transitions to done -> ends with ~2m dismissal.
	endNow := now.Add(30 * time.Second)
	host.status.syncMainActivities(target, []mainActivityInput{
		{BotID: "default", BotName: "Dex", SessionID: 1, State: api.BoardAttentionSessionStateDone},
	}, endNow)
	for _, r := range app.LiveActivities() {
		if r.Activity.ID() == priorLegacy.ID() {
			if r.End == nil || r.End.Dismissal != widget.DismissAt(endNow.Add(doneActivityDismissAfter)) {
				t.Fatalf("done activity dismissal = %+v", r.End)
			}
			if r.End.Final == nil || r.End.Final.Status != "Done" {
				t.Fatalf("done activity final content = %+v", r.End.Final)
			}
		}
	}

	// Workspace switch ends any remaining running activities immediately and resets dex_status.
	host.status.syncMainActivities(target, []mainActivityInput{
		{BotID: "default", BotName: "Dex", SessionID: 1, State: api.BoardAttentionSessionStateRunning, Busy: true, Since: endNow.UnixMilli()},
	}, endNow)
	host.switchTarget("https://other.example")
	for _, r := range app.LiveActivities() {
		if r.End == nil {
			t.Fatalf("workspace switch left running activity: %+v", r)
		}
	}
	if entries := app.Widgets()["dex_status"]; len(entries) != 1 || entries[0].URL != "dex-workspace://open" {
		t.Fatalf("workspace switch kept widget route: %+v", entries)
	}
}

func TestMainSessionLiveActivityPayloadFitsLimit(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	longCJK := strings.Repeat("需要确认是否执行线上数据库迁移并保留回滚脚本", 6)
	longOpt := strings.Repeat("确认并继续执行当前方案", 4)
	longPrompt := strings.Repeat("请帮我重构实时活动视图并验证所有边界情况", 6)

	cases := []struct {
		name  string
		in    mainActivityInput
		phase mainActivityPhase
	}{
		{
			name: "tool-running",
			in: mainActivityInput{
				BotID:     "default",
				BotName:   "Dex Assistant",
				SessionID: 1,
				State:     api.BoardAttentionSessionStateRunning,
				Busy:      true,
				Since:     now.UnixMilli(),
				StalledAt: now.Add(2 * time.Minute).UnixMilli(),
				Transcript: mainTranscriptSummary{
					runTarget:      "run-very-long-identifier",
					phase:          mainPhaseTool,
					toolName:       strings.Repeat("execute_command_", 6),
					completedTools: 12,
					promptPreview:  collapseLine(longPrompt, maxActivityPromptRunes),
				},
			},
			phase: mainPhaseTool,
		},
		{
			name: "attention-three-long-cjk-options",
			in: mainActivityInput{
				BotID:     "default",
				BotName:   "Dex Assistant",
				SessionID: 1,
				State:     api.BoardAttentionSessionStateAttention,
				TaskKey:   "T-1234",
				TaskTitle: strings.Repeat("升级生产发布流水线并验证回滚能力", 3),
				Question: &api.BoardAttentionQuestion{
					Id:      "q-long-cjk",
					Text:    longCJK,
					Options: []string{longOpt, longOpt + "二", longOpt + "三"},
				},
			},
			phase: mainPhaseAttention,
		},
		{
			name: "failed",
			in: mainActivityInput{
				BotID:     "default",
				BotName:   "Dex",
				SessionID: 1,
				State:     api.BoardAttentionSessionStateFailed,
				Transcript: mainTranscriptSummary{
					failure:       strings.Repeat("上游模型返回错误状态并重试失败 ", 6),
					promptPreview: collapseLine(longPrompt, maxActivityPromptRunes),
				},
			},
			phase: mainPhaseFailed,
		},
		{
			name: "done",
			in: mainActivityInput{
				BotID:     "default",
				BotName:   "Dex",
				SessionID: 1,
				State:     api.BoardAttentionSessionStateDone,
				Transcript: mainTranscriptSummary{
					promptPreview: collapseLine(longPrompt, maxActivityPromptRunes),
				},
			},
			phase: mainPhaseDone,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			content := buildMainActivityContent("https://dex.example", tc.in, tc.phase, false, false, "")
			raw, err := widget.ActivityState(content)
			if err != nil {
				t.Fatalf("ActivityState failed: %v", err)
			}
			if len(raw) > 4096 {
				t.Fatalf("ActivityState size = %d, want <= 4096", len(raw))
			}
		})
	}
}

func TestMainSessionLiveActivityActions(t *testing.T) {
	// The widget test host is process-wide.
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return core.View{} }, nsgotest.Widgets(true), nsgotest.LiveActivities(true))

	var mu sync.Mutex
	var aborts []string
	var answers []api.MessageInput
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/bots/default/sessions/7/abort":
			mu.Lock()
			aborts = append(aborts, r.URL.Query().Get("runTarget"))
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/bots/default/sessions/7/messages":
			var msg api.MessageInput
			if err := json.UnmarshalRead(r.Body, &msg); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			answers = append(answers, msg)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	client := &workspaceClient{origin: server.URL}
	host := workspaceHost{target: server.URL, status: startNativeStatus()}
	refreshes := 0
	refresh := func() { refreshes++ }
	now := time.Unix(1_700_000_000, 0)
	const runTarget = "run /?+"

	host.status.syncMainActivities(server.URL, []mainActivityInput{{
		BotID:     "default",
		BotName:   "Dex",
		SessionID: 7,
		State:     api.BoardAttentionSessionStateRunning,
		Busy:      true,
		Since:     now.UnixMilli(),
		Transcript: mainTranscriptSummary{
			runTarget: runTarget,
			phase:     mainPhaseWorking,
		},
	}}, now)
	activity := app.LiveActivities()[0].Activity

	// Stale stop tag must make zero HTTP calls.
	host.status.handleAction(t.Context(), client, widget.ActivityPress{
		Activity: activity,
		Action:   formatStopActionID("different-run"),
	}, refresh)
	if len(aborts) != 0 || refreshes != 0 {
		t.Fatalf("stale stop triggered request: aborts=%v refreshes=%d", aborts, refreshes)
	}

	// Valid stop sends exact runTarget and updates optimistically.
	host.status.handleAction(t.Context(), client, widget.ActivityPress{
		Activity: activity,
		Action:   formatStopActionID(runTarget),
	}, refresh)
	if len(aborts) != 1 || aborts[0] != runTarget || refreshes != 1 {
		t.Fatalf("stop got aborts=%v refreshes=%d", aborts, refreshes)
	}
	changes := app.LiveActivities()[0].Changes
	if got := changes[len(changes)-1].Content; got.Status != "Stopping" || len(got.Actions) != 0 {
		t.Fatalf("expected optimistic stopping state, got %+v", got)
	}

	// Transition to question and verify stale + valid answers.
	q := &api.BoardAttentionQuestion{Id: "q-42", Text: "Proceed?", Options: []string{"Yes", "No"}}
	host.status.syncMainActivities(server.URL, []mainActivityInput{{
		BotID:     "default",
		BotName:   "Dex",
		SessionID: 7,
		State:     api.BoardAttentionSessionStateAttention,
		Question:  q,
	}}, now.Add(5*time.Second))

	host.status.handleAction(t.Context(), client, widget.ActivityPress{
		Activity: activity,
		Action:   formatAnswerActionID("q-stale", 0),
	}, refresh)
	if len(answers) != 0 || refreshes != 1 {
		t.Fatalf("stale answer triggered request: answers=%v refreshes=%d", answers, refreshes)
	}

	host.status.handleAction(t.Context(), client, widget.ActivityPress{
		Activity: activity,
		Action:   formatAnswerActionID("q-42", 1),
	}, refresh)
	if len(answers) != 1 || answers[0].Text != "No" || answers[0].AnswersQuestionId == nil || *answers[0].AnswersQuestionId != "q-42" || refreshes != 2 {
		t.Fatalf("answer got answers=%+v refreshes=%d", answers, refreshes)
	}
	changes = app.LiveActivities()[0].Changes
	if got := changes[len(changes)-1].Content; got.Status != "Sending" || len(got.Actions) != 0 {
		t.Fatalf("expected optimistic sending state, got %+v", got)
	}
}

func TestMainSessionLiveActivityRespectsUserDismissal(t *testing.T) {
	// The widget test host is process-wide.
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return core.View{} }, nsgotest.Widgets(true), nsgotest.LiveActivities(true))
	const target = "https://dex.example"
	host := workspaceHost{target: target, status: startNativeStatus()}
	now := time.Unix(1_700_000_000, 0)
	firstSince := now.UnixMilli()

	host.status.syncMainActivities(target, []mainActivityInput{{
		BotID: "default", BotName: "Dex", SessionID: 1,
		State: api.BoardAttentionSessionStateRunning, Busy: true, Since: firstSince,
	}}, now)
	first := app.LiveActivities()[0].Activity

	// Simulate user dismissing the activity from the Lock Screen.
	if err := first.End(nil, widget.DismissNow); err != nil {
		t.Fatal(err)
	}
	// Updating the same run receives ErrActivityEnded and must not respawn it.
	host.status.syncMainActivities(target, []mainActivityInput{{
		BotID: "default", BotName: "Dex", SessionID: 1,
		State: api.BoardAttentionSessionStateRunning, Busy: true, Since: firstSince,
		Transcript: mainTranscriptSummary{phase: mainPhaseThinking},
	}}, now.Add(time.Second))
	if got := len(app.LiveActivities()); got != 1 {
		t.Fatalf("dismissed run respawned: %d activities", got)
	}

	// Re-syncing the same dismissed run stays suppressed.
	host.status.syncMainActivities(target, []mainActivityInput{{
		BotID: "default", BotName: "Dex", SessionID: 1,
		State: api.BoardAttentionSessionStateRunning, Busy: true, Since: firstSince,
		Transcript: mainTranscriptSummary{phase: mainPhaseWriting},
	}}, now.Add(2*time.Second))
	if got := len(app.LiveActivities()); got != 1 {
		t.Fatalf("same dismissed run respawned on next sync: %d activities", got)
	}

	// A new run (new Since) starts a fresh Live Activity.
	host.status.syncMainActivities(target, []mainActivityInput{{
		BotID: "default", BotName: "Dex", SessionID: 1,
		State: api.BoardAttentionSessionStateRunning, Busy: true, Since: now.Add(10 * time.Second).UnixMilli(),
	}}, now.Add(10*time.Second))
	if got := app.LiveActivities(); len(got) != 2 || got[1].End != nil {
		t.Fatalf("new run did not start a fresh activity: %+v", got)
	}
}

func TestSummarizeMainTranscriptIgnoresStreamingNoise(t *testing.T) {
	t.Parallel()
	state := transcriptState{runTarget: "r1"}
	state.apply(transcriptEvent{engine.Event{
		Type:      "snapshot",
		Running:   true,
		RunTarget: "r1",
		Items: []engine.Item{
			{Kind: "user", ID: "u1", Text: "  Ship   0.30.0  please  "},
			{Kind: "tool", ID: "t1", Name: "bash", Status: "done"},
			{Kind: "assistant", ID: "a1", Text: "Hello"},
		},
	}})
	first := summarizeMainTranscript(state, nil)
	state.apply(transcriptEvent{engine.Event{Type: "append", ID: "a1", Text: " world!"}})
	second := summarizeMainTranscript(state, nil)
	if first != second {
		t.Fatalf("streaming append changed summary: %+v vs %+v", first, second)
	}
	if first.phase != mainPhaseWriting || first.completedTools != 1 || first.promptPreview != "Ship 0.30.0 please" {
		t.Fatalf("unexpected summary: %+v", first)
	}
}

func TestUserOpensStatusLinkOnlyInMatchingWorkspace(t *testing.T) {
	t.Parallel()
	host := workspaceHost{target: "https://dex.example", ready: true}
	var routes []string
	host.send = func(_ string, value any) { routes = append(routes, value.(string)) }
	for _, link := range []string{
		"dex-workspace://open",
		statusLink("https://other.example", "/board"),
		"dex-workspace://open?tag=" + workspaceTag(host.target) + "&route=%2Fb%2Fdefault%2Fs%2F0",
		"dex-workspace://open?tag=" + workspaceTag(host.target) + "&route=%2Fb%2F..",
		"dex-workspace://open?tag=" + workspaceTag(host.target) + "&route=%2Fb%2Fdefault%2Fsettings",
	} {
		if !host.openStatusLink(link) {
			t.Fatalf("did not recognize link %q", link)
		}
	}
	if len(routes) != 0 {
		t.Fatalf("routed unsafe links: %v", routes)
	}
	host.openStatusLink(statusLink(host.target, "/b/default/s/42"))
	host.openStatusLink(statusLink(host.target, "/board"))
	if len(routes) != 2 || routes[0] != "/b/default/s/42" || routes[1] != "/board" {
		t.Fatalf("routes = %v", routes)
	}
}

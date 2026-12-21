package session_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/internal/jsonx"
	"github.com/vaayne/dex/oar/runtime"
	"github.com/vaayne/dex/oar/runtime/antigravity"
	"github.com/vaayne/dex/oar/runtime/codex"
	"github.com/vaayne/dex/oar/session"
	"github.com/vaayne/dex/oar/voyage"
)

func rawJSONString(s string) json.RawMessage { return jsonx.Marshal(s) }

func TestSessionControlsWriteRequestResponseRecords(t *testing.T) {
	s := codex.NewAdaptor().Start("thread-1", "0.178.0")
	if s.ID() != "thread-1" {
		t.Fatalf("session id = %q", s.ID())
	}
	// steer with no active turn: rejected no_active_turn, both records written.
	steer := s.Do(contract.ActionSteer, contract.RequestBody{Input: "early"})
	if steer.Kind != "rejected" || steer.Code != contract.RejectNoActiveTurn {
		t.Fatalf("steer = %+v", steer)
	}
	if steer.Seq != steer.Request.Seq || steer.RequestID != steer.Request.ID || steer.Request.Kind != contract.RecordKindRequest || steer.Request.Direction != contract.RequestToRuntime || steer.Request.Body.Kind != "steer" {
		t.Fatalf("steer request = %+v", steer.Request)
	}
	if steer.Response.Kind != contract.RecordKindResponse || steer.Response.RequestID != steer.Request.ID || steer.Response.Body.Kind != "rejected" || steer.Response.Body.Code != contract.RejectNoActiveTurn || steer.Response.Seq <= steer.Request.Seq {
		t.Fatalf("steer response = %+v", steer.Response)
	}
	records := s.Transcript()
	if len(records) != 2 || records[0].Kind != contract.RecordKindRequest || records[1].Kind != contract.RecordKindResponse {
		t.Fatalf("records = %+v", records)
	}
	events := s.Events()
	if len(events) != 1 || events[0].Kind != "control_rejected" || events[0].RequestID != steer.Request.ID || string(events[0].Code) != `"no_active_turn"` {
		t.Fatalf("events = %+v", events)
	}
	if events[0].Seq != steer.Response.Seq || events[0].SessionID != "thread-1" {
		t.Fatalf("event envelope = %+v", events[0])
	}

	prompt := s.Do(contract.ActionPrompt, contract.RequestBody{Input: "hello"})
	if prompt.Kind != "accepted" {
		t.Fatalf("prompt = %+v", prompt)
	}
	if got := s.Do(contract.ActionPrompt, contract.RequestBody{Input: "again"}); got.Kind != "rejected" || got.Code != contract.RejectBusy {
		t.Fatalf("second prompt = %+v", got)
	}
	if got := s.Do(contract.ActionSteer, contract.RequestBody{Input: "mid"}); got.Kind != "accepted" {
		t.Fatalf("steer active = %+v", got)
	}
	if got := s.Do(contract.ActionAbort, contract.RequestBody{}); got.Kind != "accepted" {
		t.Fatalf("abort active = %+v", got)
	}
	if got := s.Do(contract.ActionCompact, contract.RequestBody{}); got.Kind != "rejected" || got.Code != contract.RejectBusy {
		t.Fatalf("compact active = %+v", got)
	}
	// queue + withdraw semantics.
	q := s.Do(contract.ActionQueue, contract.RequestBody{Input: "later", InputID: "held-1"})
	if q.Kind != "accepted" || q.Request.Body.InputID != "held-1" {
		t.Fatalf("queue = %+v", q)
	}
	if got := s.Do(contract.ActionWithdraw, contract.RequestBody{InputID: "missing"}); got.Kind != "rejected" || got.Code != contract.RejectNotQueued {
		t.Fatalf("withdraw unknown = %+v", got)
	}
	w := s.Do(contract.ActionWithdraw, contract.RequestBody{InputID: "held-1"})
	if w.Kind != "accepted" {
		t.Fatalf("withdraw = %+v", w)
	}
	foundWithdrawn := false
	for _, event := range s.Events() {
		if event.Kind == "input_withdrawn" && event.InputID == "held-1" && event.RequestID == w.Request.ID {
			foundWithdrawn = true
		}
	}
	if !foundWithdrawn {
		t.Fatal("missing input_withdrawn event")
	}
	// stop_task requires a taskId.
	if got := s.Do(contract.ActionStopTask, contract.RequestBody{}); got.Kind != "rejected" || got.Code != contract.RejectUnsupported {
		t.Fatalf("stop_task empty = %+v", got)
	}
	if got := s.Do(contract.ActionStopTask, contract.RequestBody{TaskID: "task-1"}); got.Kind != "accepted" {
		t.Fatalf("stop_task = %+v", got)
	}
	// configure updates effective selection.
	cfg := s.Do(contract.ActionConfigure, contract.RequestBody{Configuration: &contract.SessionConfiguration{Model: "m-2", Effort: new("high")}})
	if cfg.Kind != "accepted" {
		t.Fatalf("configure = %+v", cfg)
	}
	if model, effort := s.Selection(); model != "m-2" || effort == nil || *effort != "high" {
		t.Fatalf("selection = %q %v", model, effort)
	}
	// frame turn_ended closes the active turn; dispose blocks later controls.
	s.AppendFrame("turn-1", "turn/completed", json.RawMessage(`{"native":true}`), contract.EventBody{
		Kind: "turn_ended", Outcome: jsonx.Marshal(contract.TurnOutcome{Kind: "completed"}),
	})
	if got := s.Do(contract.ActionAbort, contract.RequestBody{}); got.Kind != "rejected" || got.Code != contract.RejectNoActiveTurn {
		t.Fatalf("abort idle = %+v", got)
	}
	if got := s.Do(contract.ActionDispose, contract.RequestBody{}); got.Kind != "accepted" {
		t.Fatalf("dispose = %+v", got)
	}
	if got := s.Do(contract.ActionPrompt, contract.RequestBody{Input: "after"}); got.Kind != "rejected" || got.Code != contract.RejectDisposed {
		t.Fatalf("prompt after dispose = %+v", got)
	}
}

func TestAgyRefusesUnsupportedControlsAndDeclaresOriginalOptions(t *testing.T) {
	decl := antigravity.Declaration("")
	if decl.ManualCompaction == nil || decl.ManualCompaction.Kind != "unsupported" || decl.ManualCompaction.Reason != "The CLI advertises /compact, but no structured completion and attribution contract has been verified." {
		t.Fatalf("agy compaction declaration = %+v", decl.ManualCompaction)
	}
	if decl.StopTask == nil || *decl.StopTask {
		t.Fatalf("agy stopTask = %v", decl.StopTask)
	}
	for _, option := range []contract.RefusableSessionOption{contract.OptionGoals, contract.OptionFork, contract.OptionEphemeral, contract.OptionModelRequests, contract.OptionApprovals, contract.OptionUserQuestions} {
		if decl.RefusedSessionOptions[option] == "" {
			t.Errorf("agy declaration is missing refusal reason for %s", option)
		}
	}
	caps := antigravity.NewAdaptor().SessionCapabilities()
	if caps.Queue.Durable || caps.Attribution != contract.AttributionOpaque || caps.Images {
		t.Fatalf("agy session capabilities = %+v", caps)
	}
	s := antigravity.NewAdaptor().Start("conv-1", "")

	compact := s.Compact(t.Context(), contract.CompactionOptions{})
	if compact.Kind != "rejected" || compact.Code != string(contract.RejectUnsupported) || compact.Reason != decl.ManualCompaction.Reason {
		t.Fatalf("agy compact = %+v", compact)
	}
	if compact.Request.Body.Kind != "compact" || compact.Response == nil || compact.Response.Body.Code != contract.RejectUnsupported {
		t.Fatalf("agy compact evidence = %+v", compact)
	}
	for _, action := range []contract.ControlAction{contract.ActionGoalSet, contract.ActionGoalRead, contract.ActionGoalClear} {
		body := contract.RequestBody{}
		if action == contract.ActionGoalSet {
			body.Options = &contract.GoalSetOptions{Objective: "ship"}
		}
		got := s.Do(action, body)
		if got.Kind != "rejected" || got.Code != contract.RejectUnsupported || got.Reason == "" {
			t.Fatalf("agy %s = %+v", action, got)
		}
	}
	if got := s.Do(contract.ActionStopTask, contract.RequestBody{TaskID: "t"}); got.Kind != "rejected" || got.Code != contract.RejectUnsupported {
		t.Fatalf("agy stop_task = %+v", got)
	}
	if got := s.Do(contract.ActionPrompt, contract.RequestBody{Input: "hi", Images: []contract.InputImage{{Path: "/tmp/x.png"}}}); got.Kind != "rejected" || got.Code != contract.RejectUnsupported {
		t.Fatalf("agy image prompt = %+v", got)
	}
	if got := s.Do(contract.ActionPrompt, contract.RequestBody{Input: "hi"}); got.Kind != "accepted" {
		t.Fatalf("agy prompt = %+v", got)
	}
	if got := s.Do(contract.ActionSteer, contract.RequestBody{Input: "more"}); got.Kind != "accepted" {
		t.Fatalf("agy steer = %+v", got)
	}
	q := s.Do(contract.ActionQueue, contract.RequestBody{Input: "later", InputID: "q1"})
	if q.Kind != "accepted" || q.Response.Body.Queued != "adapter" {
		t.Fatalf("agy queue = %+v", q)
	}
	if got := s.Do(contract.ActionWithdraw, contract.RequestBody{InputID: "q1"}); got.Kind != "accepted" {
		t.Fatalf("agy withdraw = %+v", got)
	}
	if s.Compacting() {
		t.Fatal("agy compaction must not be active")
	}
}

func TestCodexDeclarationsMatchOriginalVersionGates(t *testing.T) {
	old := codex.Declaration("0.106.0")
	if old.RefusedSessionOptions[contract.OptionUserQuestions] == "" || old.RefusedSessionOptions[contract.OptionEphemeral] == "" {
		t.Fatalf("old codex refusals = %+v", old.RefusedSessionOptions)
	}
	if old.TaskEventTypes != nil || old.SubagentResults != nil || old.FileChanges != nil || old.NativeSessionFile != nil || old.ContextUsage != nil {
		t.Fatalf("old codex gates leaked: %+v", old)
	}
	if old.ManualCompaction == nil || old.ManualCompaction.Kind != "supported" || old.ManualCompaction.ActiveTurn != "reject" {
		t.Fatalf("codex compaction = %+v", old.ManualCompaction)
	}
	mid := codex.Declaration("0.160.1")
	if mid.RefusedSessionOptions[contract.OptionUserQuestions] != "" || mid.RefusedSessionOptions[contract.OptionEphemeral] == "" {
		t.Fatalf("0.160.1 refusals = %+v", mid.RefusedSessionOptions)
	}
	if mid.FileChanges == nil || !*mid.FileChanges || mid.ContextUsage == nil {
		t.Fatalf("0.160.1 gates = %+v", mid)
	}
	if len(mid.TaskEventTypes) != 1 || mid.TaskEventTypes[0] != contract.TaskTypeAgent {
		t.Fatalf("task event types = %+v", mid.TaskEventTypes)
	}
	newest := codex.Declaration("0.178.0")
	if _, refused := newest.RefusedSessionOptions[contract.OptionUserQuestions]; refused {
		t.Fatal("0.178.0 must not refuse user questions")
	}
	if _, refused := newest.RefusedSessionOptions[contract.OptionEphemeral]; refused {
		t.Fatal("0.178.0 must not refuse ephemeral")
	}
	if newest.SubagentResults == nil || newest.SubagentResults.Background != "child_text" || newest.McpStartup == nil || newest.McpStartup.Kind != "per_server" {
		t.Fatalf("0.178.0 gates = %+v", newest)
	}
	if newest.NativeSessionFile == nil || !*newest.NativeSessionFile {
		t.Fatal("nativeSessionFile gate")
	}
	caps := codex.NewAdaptor().SessionCapabilities()
	if !caps.Queue.Durable || caps.Attribution != contract.AttributionNested || !caps.Images {
		t.Fatalf("codex session capabilities = %+v", caps)
	}
	if runtime.VersionNumber("codex-cli 0.178.0") != "0.178.0" || runtime.VersionNumber("1.5.32") != "1.5.32" || runtime.VersionNumber("unknown") != "" {
		t.Fatalf("version extraction: %q %q", runtime.VersionNumber("codex-cli 0.178.0"), runtime.VersionNumber("unknown"))
	}
}

func waitCompacting(t *testing.T, s *session.Session) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if s.Compacting() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("compaction never became active")
}

func TestCompactionLifecycleStatesAndRecovery(t *testing.T) {
	t.Run("completed", func(t *testing.T) {
		s := codex.NewAdaptor().Start("t-1", "0.178.0")
		done := make(chan contract.CompactionOutcome, 1)
		go func() { done <- s.Compact(t.Context(), contract.CompactionOptions{}) }()
		waitCompacting(t, s)
		s.AppendFrame("turn-1", "item/started", json.RawMessage(`{"item":{"type":"contextCompaction"}}`), contract.EventBody{Kind: "compaction_started"})
		s.AppendFrame("turn-1", "item/completed", json.RawMessage(`{"item":{"type":"contextCompaction"}}`), contract.EventBody{Kind: "compaction_ended", Outcome: rawJSONString("completed")})
		outcome := <-done
		if outcome.Kind != "completed" || outcome.Frame == nil || outcome.Response == nil || outcome.Request.Body.Kind != "compact" {
			t.Fatalf("outcome = %+v", outcome)
		}
		if s.Compacting() {
			t.Fatal("compaction still active after settlement")
		}
		// A new compaction is admitted after settlement.
		done2 := make(chan contract.CompactionOutcome, 1)
		go func() { done2 <- s.Compact(t.Context(), contract.CompactionOptions{}) }()
		waitCompacting(t, s)
		s.AppendFrame("turn-2", "item/completed", json.RawMessage(`{}`), contract.EventBody{Kind: "compaction_ended", Outcome: rawJSONString("aborted")})
		if second := <-done2; second.Kind != "aborted" {
			t.Fatalf("second outcome = %+v", second)
		}
	})
	t.Run("failed", func(t *testing.T) {
		s := codex.NewAdaptor().Start("t-2", "0.178.0")
		done := make(chan contract.CompactionOutcome, 1)
		go func() { done <- s.Compact(t.Context(), contract.CompactionOptions{}) }()
		waitCompacting(t, s)
		s.AppendFrame("turn-1", "item/completed", json.RawMessage(`{}`), contract.EventBody{Kind: "compaction_ended", Outcome: rawJSONString("failed"), Reason: "provider said no"})
		outcome := <-done
		if outcome.Kind != "failed" || outcome.Code != "native_failed" || outcome.Reason != "provider said no" || outcome.Frame == nil {
			t.Fatalf("outcome = %+v", outcome)
		}
	})
	t.Run("timeout keeps operation active until native end", func(t *testing.T) {
		s := codex.NewAdaptor().Start("t-3", "0.178.0")
		outcome := s.Compact(t.Context(), contract.CompactionOptions{TimeoutMs: 5})
		if outcome.Kind != "unconfirmed" || outcome.Code != "timeout" || s.Compacting() != true {
			t.Fatalf("timeout outcome = %+v compacting=%v", outcome, s.Compacting())
		}
		if got := s.Do(contract.ActionPrompt, contract.RequestBody{Input: "blocked"}); got.Kind != "rejected" || got.Code != contract.RejectBusy {
			t.Fatalf("prompt during compacting = %+v", got)
		}
		s.AppendFrame("turn-1", "item/completed", json.RawMessage(`{}`), contract.EventBody{Kind: "compaction_ended", Outcome: rawJSONString("completed")})
		if s.Compacting() {
			t.Fatal("compaction should settle after native end")
		}
	})
	t.Run("signal before dispatch aborts", func(t *testing.T) {
		s := codex.NewAdaptor().Start("t-4", "0.178.0")
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		outcome := s.Compact(ctx, contract.CompactionOptions{})
		if outcome.Kind != "rejected" || outcome.Code != string(contract.RejectAborted) {
			t.Fatalf("pre-aborted outcome = %+v", outcome)
		}
		if len(s.Transcript()) != 2 {
			t.Fatalf("pre-aborted must record request and rejection only, got %d", len(s.Transcript()))
		}
	})
	t.Run("signal during observation unconfirmed", func(t *testing.T) {
		s := codex.NewAdaptor().Start("t-5", "0.178.0")
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan contract.CompactionOutcome, 1)
		go func() { done <- s.Compact(ctx, contract.CompactionOptions{}) }()
		waitCompacting(t, s)
		cancel()
		outcome := <-done
		if outcome.Kind != "unconfirmed" || outcome.Code != "signal" {
			t.Fatalf("signal outcome = %+v", outcome)
		}
	})
	t.Run("dispose settles unconfirmed disposed", func(t *testing.T) {
		s := codex.NewAdaptor().Start("t-6", "0.178.0")
		done := make(chan contract.CompactionOutcome, 1)
		go func() { done <- s.Compact(t.Context(), contract.CompactionOptions{}) }()
		waitCompacting(t, s)
		if got := s.Do(contract.ActionDispose, contract.RequestBody{}); got.Kind != "accepted" {
			t.Fatalf("dispose = %+v", got)
		}
		outcome := <-done
		if outcome.Kind != "unconfirmed" || outcome.Code != "disposed" {
			t.Fatalf("dispose outcome = %+v", outcome)
		}
	})
	t.Run("runtime exit settles unconfirmed runtime_exited", func(t *testing.T) {
		s := codex.NewAdaptor().Start("t-7", "0.178.0")
		done := make(chan contract.CompactionOutcome, 1)
		go func() { done <- s.Compact(t.Context(), contract.CompactionOptions{}) }()
		waitCompacting(t, s)
		s.MarkExited(new(7), "crashed")
		outcome := <-done
		if outcome.Kind != "unconfirmed" || outcome.Code != "runtime_exited" {
			t.Fatalf("exit outcome = %+v", outcome)
		}
		if got := s.Do(contract.ActionPrompt, contract.RequestBody{Input: "x"}); got.Kind != "rejected" || got.Code != contract.RejectRuntimeExited {
			t.Fatalf("prompt after exit = %+v", got)
		}
		foundExited := false
		for _, event := range s.Events() {
			if event.Kind == "exited" && string(event.Code) == "7" && event.Reason == "crashed" {
				foundExited = true
			}
		}
		if !foundExited {
			t.Fatal("missing exited event")
		}
	})
}

func TestApprovalAndQuestionControls(t *testing.T) {
	s := codex.NewAdaptor().Start("t-app", "0.178.0")
	if got := s.AnswerApproval("missing", contract.ApprovalDecision{Kind: "allow_once"}); got.Kind != "rejected" || got.Code != "unknown_request" {
		t.Fatalf("unknown approval = %+v", got)
	}
	approval := s.AppendAppRequest("item/commandExecution/requestApproval", json.RawMessage(`{"command":"ls"}`))
	if approval.Direction != contract.RequestToApp || approval.Body.Kind != "native" || approval.Body.Type != "item/commandExecution/requestApproval" {
		t.Fatalf("approval request = %+v", approval)
	}
	if got := s.AnswerApproval(approval.ID, contract.ApprovalDecision{Kind: "allow_once"}); got.Kind != "answered" || got.Seq == nil || got.Response == nil || got.Response.Body.Kind != "answered" {
		t.Fatalf("answer approval = %+v", got)
	}
	if got := s.AnswerApproval(approval.ID, contract.ApprovalDecision{Kind: "allow_once"}); got.Kind != "rejected" || got.Code != "unknown_request" {
		t.Fatalf("second approval = %+v", got)
	}
	question := s.AppendAppRequest("item/tool/requestUserInput", json.RawMessage(`{"questions":[]}`))
	if got := s.AnswerQuestion(question.ID, contract.UserQuestionAnswer{Kind: "declined"}); got.Kind != "answered" {
		t.Fatalf("answer question = %+v", got)
	}
	events := s.Events()
	appRequests, appAnswered := 0, 0
	for _, event := range events {
		switch event.Kind {
		case "app_request":
			appRequests++
			if event.Type == "" || !strings.HasPrefix(event.RequestID, "app-") {
				t.Fatalf("bad app_request event: %+v", event)
			}
		case "app_answered":
			appAnswered++
		}
	}
	if appRequests != 2 || appAnswered != 2 {
		t.Fatalf("app events = %d/%d", appRequests, appAnswered)
	}
}

func TestSessionJSONLDecodePreservesUnknownFieldsAndTerminalRecords(t *testing.T) {
	s := codex.NewAdaptor().Start("thread-jsonl", "0.178.0")
	s.Do(contract.ActionPrompt, contract.RequestBody{Input: "hi"})
	s.AppendFrame("turn-1", "item/agentMessage/delta", json.RawMessage(`{"method":"item/agentMessage/delta"}`),
		contract.EventBody{Kind: "text_delta", Text: "hello", MessageID: "m1"},
		contract.EventBody{Kind: "reasoning", Content: jsonx.Marshal(contract.ReasoningContent{Kind: "redacted"})},
		contract.EventBody{Kind: "usage", Usage: &contract.UsageReport{Context: &contract.ContextUsage{Tokens: new(int64(10)), ContextWindow: new(int64(100))}, Tokens: &contract.TokenTotals{Input: 10, Output: 2}}},
	)
	s.AppendFrame("turn-1", "turn/completed", json.RawMessage(`{"turn":{"id":"turn-1","status":"completed"}}`),
		contract.EventBody{Kind: "turn_ended", Outcome: jsonx.Marshal(contract.TurnOutcome{Kind: "completed"}), ForkAnchor: "turn-1"})

	records := s.Transcript()
	var prevSeq int64
	for _, record := range records {
		line, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		if !json.Valid(line) {
			t.Fatalf("invalid record line: %s", line)
		}
		var decoded contract.RawEvent
		if err := json.Unmarshal(line, &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.Seq <= prevSeq {
			t.Fatalf("seq %d <= %d", decoded.Seq, prevSeq)
		}
		prevSeq = decoded.Seq
		if decoded.SessionID != "thread-jsonl" {
			t.Fatalf("session = %q", decoded.SessionID)
		}
	}
	events := s.Events()
	var terminal *contract.Event
	for i := range events {
		if events[i].Kind == "turn_ended" {
			terminal = &events[i]
		}
	}
	if terminal == nil || !strings.Contains(string(terminal.Outcome), `"completed"`) || terminal.ForkAnchor != "turn-1" || terminal.SpanID != "turn-1" {
		t.Fatalf("terminal event = %+v", terminal)
	}
	// Unknown fields on the original FrameBody and on Record survive round trips.
	env := contract.RecordEnvelope{SessionID: "s", AgentPath: []string{}, Seq: 1, ReceivedAt: 2}
	frame := contract.Frame{
		RecordEnvelope: env,
		Kind:           contract.RecordKindFrame,
		Body: contract.FrameBody{Type: "vendor/future", Native: json.RawMessage(`{"n":1}`), Events: []contract.RuntimeEventBody{},
			Extra: map[string]json.RawMessage{"vendorFuture": json.RawMessage(`{"kept":true}`)}},
	}
	line, err := json.Marshal(frame)
	if err != nil || !strings.Contains(string(line), `"vendorFuture":{"kept":true}`) {
		t.Fatalf("frame unknown field lost: %s (%v)", line, err)
	}
	var decoded contract.Frame
	if err := json.Unmarshal(line, &decoded); err != nil || string(decoded.Body.Extra["vendorFuture"]) != `{"kept":true}` || string(decoded.Body.Native) != `{"n":1}` {
		t.Fatalf("frame round trip: %+v %v", decoded, err)
	}
	record := voyage.Record{Kind: "frame", Seq: 3, SessionID: "s", Extra: map[string]json.RawMessage{"providerFuture": json.RawMessage(`{"x":1}`)}}
	line, err = json.Marshal(record)
	if err != nil || !strings.Contains(string(line), `"providerFuture":{"x":1}`) {
		t.Fatalf("record unknown field lost: %s (%v)", line, err)
	}
	var back voyage.Record
	if err := json.Unmarshal(line, &back); err != nil || string(back.Extra["providerFuture"]) != `{"x":1}` {
		t.Fatalf("record round trip: %+v %v", back, err)
	}
}

func TestSessionResumeReplaysTranscript(t *testing.T) {
	codex := codex.NewAdaptor()
	first := codex.Start("thread-r", "0.178.0")
	first.Do(contract.ActionPrompt, contract.RequestBody{Input: "one"})
	first.AppendFrame("turn-1", "turn/completed", json.RawMessage(`{}`), contract.EventBody{Kind: "turn_ended", Outcome: jsonx.Marshal(contract.TurnOutcome{Kind: "completed"})})
	raw := first.Transcript()
	resumed := codex.Resume("thread-r", "0.178.0", raw)
	if len(resumed.Transcript()) != len(raw) || len(resumed.Events()) != len(first.Events()) {
		t.Fatalf("resume transcript = %d/%d", len(resumed.Transcript()), len(raw))
	}
	// seq continues after the replayed max.
	next := resumed.Do(contract.ActionPrompt, contract.RequestBody{Input: "two"})
	if next.Seq <= raw[len(raw)-1].Seq {
		t.Fatalf("resume seq = %d after %d", next.Seq, raw[len(raw)-1].Seq)
	}
	if len(raw) != len(first.Transcript()) {
		t.Fatal("Transcript must return a copy")
	}
}

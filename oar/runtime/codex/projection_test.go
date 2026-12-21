package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/internal/jsonx"
)

func readFixtureLines(t *testing.T, name string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "original", name))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func canonicalJSON(t *testing.T, raw []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("canonical json: %v\n%s", err, raw)
	}
	return v
}

func codexMethod(t *testing.T, line string) string {
	t.Helper()
	var row struct {
		Method string `json:"method"`
	}
	if err := json.Unmarshal([]byte(line), &row); err != nil {
		t.Fatalf("fixture line: %v\n%s", err, line)
	}
	return row.Method
}

func foldCodexFixture(t *testing.T, name string) (*ProjectionState, []contract.FrameBody, [][2]string) {
	t.Helper()
	state := InitialProjection("thread-root")
	var frames []contract.FrameBody
	var observables [][2]string
	for _, line := range readFixtureLines(t, name) {
		method := codexMethod(t, line)
		body := state.FoldNotification(method, json.RawMessage(line))
		frames = append(frames, body)
		for _, event := range body.Events {
			if event.Kind == "text_delta" || event.Kind == "tool_call_started" {
				observables = append(observables, [2]string{method, string(jsonx.Marshal(event))})
			}
		}
	}
	return state, frames, observables
}

// TestCodexOriginalFixtureMetadata replays the original repository fixtures
// (tests/replay/fixtures/codex-*.raw.jsonl at commit 82dde9bf) and compares
// every projected text_delta/tool_call_started event against the original
// repository's metadata snapshots.
func TestCodexOriginalFixtureMetadata(t *testing.T) {
	for _, scenario := range []string{"message-completed-only", "message-streamed", "mcp-echo"} {
		t.Run(scenario, func(t *testing.T) {
			_, _, observables := foldCodexFixture(t, "codex-"+scenario+".raw.jsonl")
			var expected []struct {
				Method string          `json:"method"`
				Event  json.RawMessage `json:"event"`
			}
			data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "original", "codex-"+scenario+".metadata.json"))
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &expected); err != nil {
				t.Fatal(err)
			}
			if len(observables) != len(expected) {
				t.Fatalf("observables=%d expected=%d\n%+v", len(observables), len(expected), observables)
			}
			for i, want := range expected {
				if observables[i][0] != want.Method {
					t.Fatalf("event %d method=%q want %q", i, observables[i][0], want.Method)
				}
				got := canonicalJSON(t, []byte(observables[i][1]))
				exp := canonicalJSON(t, want.Event)
				if !reflect.DeepEqual(got, exp) {
					t.Fatalf("event %d\ngot:  %s\nwant: %s", i, observables[i][1], want.Event)
				}
			}
		})
	}
}

func TestCodexOriginalToolRoundAndFileChangeFixtures(t *testing.T) {
	_, frames, _ := foldCodexFixture(t, "codex-tool-round.raw.jsonl")
	var textDeltas, toolStarted, toolEnded, usage, turnEnded, turnActive int
	var commandInput string
	for _, frame := range frames {
		for _, event := range frame.Events {
			switch event.Kind {
			case "text_delta":
				textDeltas++
			case "tool_call_started":
				toolStarted++
				if event.Tool == "commandExecution" {
					commandInput = event.Input
				}
			case "tool_call_ended":
				toolEnded++
				if len(event.Content) == 0 || !strings.Contains(string(event.Content), "oar-codex-marker") {
					t.Fatalf("command tool end = %+v", event)
				}
			case "usage":
				usage++
			case "turn_ended":
				turnEnded++
				if !strings.Contains(string(event.Outcome), `"completed"`) {
					t.Fatalf("turn outcome = %s", event.Outcome)
				}
			case "turn_active":
				turnActive++
			}
		}
	}
	if textDeltas == 0 || toolStarted == 0 || toolEnded == 0 || turnEnded != 1 || turnActive != 1 {
		t.Fatalf("tool-round projection counts: text=%d started=%d ended=%d usage=%d turn_ended=%d active=%d", textDeltas, toolStarted, toolEnded, usage, turnEnded, turnActive)
	}
	if commandInput == "" {
		t.Fatal("commandExecution input missing")
	}

	_, changeFrames, _ := foldCodexFixture(t, "codex-file-change.raw.jsonl")
	var changes []contract.FileChange
	var sawUsage bool
	for _, frame := range changeFrames {
		for _, event := range frame.Events {
			if event.Kind == "tool_call_ended" && len(event.FileChanges) > 0 {
				changes = append(changes, event.FileChanges...)
			}
			if event.Kind == "usage" && event.Usage != nil && event.Usage.Tokens != nil {
				sawUsage = true
			}
		}
	}
	if len(changes) == 0 {
		t.Fatal("file-change fixture produced no FileChanges")
	}
	for _, change := range changes {
		switch change.Kind {
		case "added", "modified", "deleted", "unknown":
		default:
			t.Fatalf("unexpected file change kind %q", change.Kind)
		}
	}
	if !sawUsage {
		t.Fatal("file-change fixture produced no token usage")
	}
}

func TestCodexOriginalSubagentFixtureGraphAndTasks(t *testing.T) {
	state, frames, _ := foldCodexFixture(t, "codex-subagent.raw.jsonl")
	var taskStarted, taskEnded, turnEnded int
	for _, frame := range frames {
		for _, event := range frame.Events {
			switch event.Kind {
			case "task_started":
				taskStarted++
				if event.TaskID != "thread-child" || event.TaskType != contract.TaskTypeAgent || event.NativeType != "subAgent" || event.ChildSessionID != "thread-child" {
					t.Fatalf("task_started = %+v", event)
				}
			case "task_ended":
				taskEnded++
				if event.TaskID != "thread-child" || event.Status != string(contract.TaskCompleted) {
					t.Fatalf("task_ended = %+v", event)
				}
			case "turn_ended":
				turnEnded++
			}
		}
	}
	if taskStarted != 1 || taskEnded != 1 || turnEnded != 2 {
		t.Fatalf("subagent counts: started=%d ended=%d turns=%d", taskStarted, taskEnded, turnEnded)
	}
	links := 0
	for _, edge := range state.Edges {
		if edge.Parent == "thread-root" && edge.Child == "thread-child" && edge.Via == "tool_call" {
			links++
		}
	}
	if links < 2 {
		t.Fatalf("subagent edges = %+v", state.Edges)
	}
}

func TestCodexSyntheticLifecycleAndFailureClassification(t *testing.T) {
	state := InitialProjection("root")
	fold := func(method, params string) contract.FrameBody {
		return state.FoldNotification(method, json.RawMessage(params))
	}
	// Retry counter increments per thread until a turn completes.
	retry := fold("error", `{"threadId":"root","willRetry":true,"error":{"message":"overloaded","additionalDetails":"retry 1"}}`)
	if len(retry.Events) != 1 || retry.Events[0].Kind != "retry" || retry.Events[0].Attempt == nil || *retry.Events[0].Attempt != 1 || retry.Events[0].Reason != "overloaded: retry 1" {
		t.Fatalf("retry = %+v", retry.Events)
	}
	retry2 := fold("error", `{"threadId":"root","willRetry":true,"error":{"message":"again"}}`)
	if len(retry2.Events) != 1 || *retry2.Events[0].Attempt != 2 {
		t.Fatalf("second retry = %+v", retry2.Events)
	}
	// Last error detail flows into a failed turn reason and its class.
	quota := fold("turn/completed", `{"threadId":"root","turn":{"id":"t1","status":"failed","error":{"message":"","codexErrorInfo":"usageLimitExceeded"}}}`)
	if len(quota.Events) != 1 || quota.Events[0].Kind != "turn_ended" {
		t.Fatalf("quota turn = %+v", quota.Events)
	}
	var outcome contract.TurnOutcome
	if err := json.Unmarshal(quota.Events[0].Outcome, &outcome); err != nil {
		t.Fatal(err)
	}
	if outcome.Kind != "failed" || outcome.Failure != contract.FailureQuota || !strings.HasPrefix(outcome.Reason, "failed: ") || quota.Events[0].ForkAnchor != "t1" {
		t.Fatalf("quota outcome = %+v", outcome)
	}
	// Interrupted turns report aborted without a failure class.
	interrupted := fold("turn/completed", `{"threadId":"root","turn":{"id":"t2","status":"interrupted"}}`)
	var aborted contract.TurnOutcome
	if err := json.Unmarshal(interrupted.Events[0].Outcome, &aborted); err != nil || aborted.Kind != "aborted" || aborted.Failure != "" {
		t.Fatalf("interrupted outcome = %+v %v", aborted, err)
	}
	// Transport variants take their class from the HTTP status.
	transport := fold("turn/completed", `{"threadId":"root","turn":{"id":"t3","status":"failed","error":{"codexErrorInfo":{"httpConnectionFailed":{"httpStatusCode":429}}}}}`)
	if err := json.Unmarshal(transport.Events[0].Outcome, &outcome); err != nil || outcome.Failure != contract.FailureRateLimited || outcome.Status == nil || *outcome.Status != 429 {
		t.Fatalf("transport outcome = %+v %v", outcome, err)
	}
	// Goals, MCP startup, settings and reasoning project into typed events.
	goal := fold("thread/goal/updated", `{"threadId":"root","goal":{"objective":"ship","status":"active","tokenBudget":100,"tokensUsed":5}}`)
	if len(goal.Events) != 1 || goal.Events[0].Kind != "goal_changed" || !strings.Contains(string(goal.Events[0].Goal), `"objective":"ship"`) {
		t.Fatalf("goal = %+v", goal.Events)
	}
	cleared := fold("thread/goal/cleared", `{"threadId":"root"}`)
	if len(cleared.Events) != 1 || string(cleared.Events[0].Goal) != "null" {
		t.Fatalf("goal cleared = %+v", cleared.Events)
	}
	startup := fold("mcpServer/startupStatus/updated", `{"threadId":"root","name":"dex","status":"starting"}`)
	if len(startup.Events) != 1 || startup.Events[0].Kind != "mcp_server_startup" || startup.Events[0].Status != "pending" {
		t.Fatalf("mcp startup = %+v", startup.Events)
	}
	settings := fold("thread/settings/updated", `{"threadId":"root","threadSettings":{"model":"m-9","effort":null,"serviceTier":"priority"}}`)
	var sawModel, sawEffortNull, sawTier bool
	for _, event := range settings.Events {
		switch event.Kind {
		case "model":
			sawModel = event.Model == "m-9"
		case "effort":
			sawEffortNull = string(event.Effort) == "null"
		case "service_tier":
			sawTier = event.ServiceTier == "priority"
		}
	}
	if !sawModel || !sawEffortNull || !sawTier {
		t.Fatalf("settings events = %+v", settings.Events)
	}
	reasoning := fold("rawResponseItem/completed", `{"threadId":"root","item":{"type":"reasoning","summary":[{"text":"a"}],"content":[{"text":"b"}]}}`)
	if len(reasoning.Events) != 1 || reasoning.Events[0].Kind != "reasoning" || !strings.Contains(string(reasoning.Events[0].Content), `"text":"a\nb"`) {
		t.Fatalf("reasoning = %+v", reasoning.Events)
	}
	// Compaction lifecycle: item start/end plus deprecated duplicate notification.
	compactionStart := fold("item/started", `{"threadId":"root","item":{"type":"contextCompaction","id":"c1"}}`)
	if len(compactionStart.Events) != 1 || compactionStart.Events[0].Kind != "compaction_started" || !state.Compacting {
		t.Fatalf("compaction start = %+v", compactionStart.Events)
	}
	compactionEnd := fold("item/completed", `{"threadId":"root","item":{"type":"contextCompaction","id":"c1"}}`)
	if len(compactionEnd.Events) != 1 || compactionEnd.Events[0].Kind != "compaction_ended" || string(compactionEnd.Events[0].Outcome) != `"completed"` || state.Compacting {
		t.Fatalf("compaction end = %+v", compactionEnd.Events)
	}
	if duplicate := fold("thread/compacted", `{"threadId":"root"}`); len(duplicate.Events) != 0 {
		t.Fatalf("duplicate compaction ended = %+v", duplicate.Events)
	}
}

package antigravity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/internal/jsonx"
)

func TestAgyACPProjectionFromOriginalVendorTrace(t *testing.T) {

	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "original", "opencode-acp-v2-child.json"))
	if err != nil {
		t.Fatal(err)
	}
	var trace struct {
		Notifications []struct {
			SessionID string          `json:"sessionId"`
			Update    json.RawMessage `json:"update"`
		} `json:"notifications"`
	}
	if err := json.Unmarshal(data, &trace); err != nil {
		t.Fatal(err)
	}
	session := NewAdaptor().Start("conv-trace", "")
	state := NewProjectionState()
	for _, notification := range trace.Notifications {
		FoldSessionUpdate(session, notification.Update, state)
	}
	var text, started, ended, usage int
	var messages []string
	for _, event := range session.Events() {
		switch event.Kind {
		case "text_delta":
			text++
			messages = append(messages, event.Text)
		case "tool_call_started":
			started++
		case "tool_call_ended":
			ended++
			if len(event.Content) == 0 {
				t.Fatalf("tool_call_ended without content: %+v", event)
			}
		case "usage":
			usage++
			if event.Usage == nil || event.Usage.Context == nil || event.Usage.Context.Tokens == nil || *event.Usage.Context.Tokens != 4161 || *event.Usage.Context.ContextWindow != 200000 || event.Usage.Context.Percent == nil || *event.Usage.Context.Percent != 2 {
				t.Fatalf("usage event = %+v", event.Usage)
			}
		}
	}
	if text != 2 || started != 2 || ended != 2 || usage != 1 {
		t.Fatalf("ACP trace projection counts: text=%d started=%d ended=%d usage=%d", text, started, ended, usage)
	}
	if !strings.Contains(strings.Join(messages, ","), "CHILD-OK-7731") {
		t.Fatalf("trace messages = %v", messages)
	}
}

func TestAgyACPProjectionDetailsAndPromptOutcome(t *testing.T) {
	state := NewProjectionState()
	updates := []string{
		`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"thinking"}}`,
		`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":""}}`,
		`{"sessionUpdate":"agent_thought_chunk","content":{"type":"image","data":"x"}}`,
		`{"sessionUpdate":"tool_call","toolCallId":"c1","title":"Bash","kind":"execute","status":"pending","rawInput":{"command":"ls"}}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"in_progress","rawInput":{"command":"ls -la"}}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"in_progress","rawOutput":{"text":"partial"}}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"completed","content":[{"type":"content","content":{"type":"text","text":"done"}}],"rawOutput":{"exit_code":3}}`,
		`{"sessionUpdate":"config_option_update","configOptions":[{"id":"model","currentValue":"gemini"},{"category":"thought_level","currentValue":"high"}]}`,
		`{"sessionUpdate":"available_commands_update"}`,
	}
	s := NewAdaptor().Start("conv-1", "")
	var all []contract.EventBody
	for _, raw := range updates {
		all = append(all, state.ProjectSessionUpdate(jsonx.DecodeParams(json.RawMessage(raw)))...)
	}
	var sawReasoning, sawInputUpdate, sawProgress, sawEndExit bool
	var sawEffortHigh, sawModelGemini bool
	for _, event := range all {
		switch event.Kind {
		case "reasoning":
			sawReasoning = true
		case "tool_call_input":
			sawInputUpdate = event.Input == `{"command":"ls -la"}`
		case "tool_call_progress":
			sawProgress = event.Output == "partial"
		case "tool_call_ended":
			if string(event.ExitCode) != "3" || event.Result != "ok" || !strings.Contains(string(event.Content), `"text":"done"`) {
				t.Fatalf("tool end = %+v", event)
			}
			sawEndExit = true
		case "effort":
			sawEffortHigh = string(event.Effort) == `"high"`
		case "model":
			sawModelGemini = event.Model == "gemini"
		}
	}
	if !sawReasoning || !sawInputUpdate || !sawProgress || !sawEndExit || !sawEffortHigh || !sawModelGemini {
		t.Fatalf("ACP details missing: reasoning=%v input=%v progress=%v end=%v effort=%v model=%v", sawReasoning, sawInputUpdate, sawProgress, sawEndExit, sawEffortHigh, sawModelGemini)
	}
	// Prompt outcome mapping per defaultAcpPromptOutcome.
	if got := PromptOutcome("cancelled"); got.Kind != "aborted" {
		t.Fatalf("cancelled outcome = %+v", got)
	}
	if got := PromptOutcome("refusal"); got.Kind != "failed" || got.Failure != contract.FailureModelRefused || got.Reason != "refusal" {
		t.Fatalf("refusal outcome = %+v", got)
	}
	if got := PromptOutcome("end_turn"); got.Kind != "completed" {
		t.Fatalf("completed outcome = %+v", got)
	}
	_ = s
}

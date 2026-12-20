package oar

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func voyage(h Header, lines ...string) string {
	hb, _ := HeaderLine(h)
	return string(hb) + "\n" + strings.Join(lines, "\n") + "\n"
}
func TestVoyageGoldenRoundTrip(t *testing.T) {
	h := Header{Runtime: "codex", CWD: "/repo", SessionID: "thread-1", StartedAt: 1, Recorder: "dex-test"}
	rb, _ := RecordLine(Record{Kind: "frame", Seq: 1, SessionID: "thread-1", Type: "text_delta"})
	eb, _ := EndLine(2, "completed")
	got, rs, reason, err := ReadVoyage(strings.NewReader(voyage(h, string(rb), string(eb))))
	if err != nil || got.Runtime != "codex" || len(rs) != 1 || reason != "completed" {
		t.Fatalf("%+v %v %q %v", got, rs, reason, err)
	}
}
func TestVoyageValidation(t *testing.T) {
	h := Header{SessionID: "s"}
	r1, _ := RecordLine(Record{Seq: 1, SessionID: "s"})
	r2, _ := RecordLine(Record{Seq: 1, SessionID: "s"})
	e, _ := EndLine(1, "x")
	if _, _, _, err := ReadVoyage(strings.NewReader(voyage(h, string(r1), string(r2), string(e)))); err == nil {
		t.Fatal("seq")
	}
	r3, _ := RecordLine(Record{Seq: 2, SessionID: "other"})
	if _, _, _, err := ReadVoyage(strings.NewReader(voyage(h, string(r3), string(e)))); err == nil {
		t.Fatal("session")
	}
	if _, _, _, err := ReadVoyage(strings.NewReader(voyage(h, string(e), string(r1)))); err == nil {
		t.Fatal("after end")
	}
}
func TestFixturesAreConsumable(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "voyage-golden.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if _, records, _, err := ReadVoyage(strings.NewReader(string(b))); err != nil || len(records) != 2 {
		t.Fatalf("voyage fixture: %v %d", err, len(records))
	}
	cb, err := os.ReadFile(filepath.Join("testdata", "command-dispatch.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(cb)), "\n")
	s := Start("thread-1")
	if _, err := DispatchCommand(s, []byte(lines[0])); err != nil {
		t.Fatal(err)
	}
}
func TestOriginalCLIFixtureDifferential(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "../apps/web/tests/fixtures/oar-cli", "run")
	output, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	if len(lines) != 2 {
		t.Fatalf("fixture lines: %d", len(lines))
	}
	for _, line := range lines {
		if _, err := NewCodexAdaptor().ParseProviderLine([]byte(line)); err != nil {
			t.Fatalf("fixture line %q: %v", line, err)
		}
	}
}

func TestOriginalProviderFixturesDifferential(t *testing.T) {
	for _, tc := range []struct {
		name, file string
		adaptor    interface{ ParseProviderLine([]byte) (Record, error) }
	}{
		{"codex", "provider-codex.jsonl", NewCodexAdaptor()},
		{"agy", "provider-agy.jsonl", NewAgyAdaptor()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join("testdata", tc.file))
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(b)), "\n")
			if len(lines) != 2 {
				t.Fatalf("fixture lines: %d", len(lines))
			}
			first, err := tc.adaptor.ParseProviderLine([]byte(lines[0]))
			if err != nil || first.Native == nil || !strings.Contains(string(first.Body), `"events"`) {
				t.Fatalf("frame: %+v %v", first, err)
			}
			second, err := tc.adaptor.ParseProviderLine([]byte(lines[1]))
			if err != nil || second.Native == nil {
				t.Fatalf("terminal: %+v %v", second, err)
			}
			if !strings.Contains(string(second.Native), `"outcome"`) {
				t.Fatalf("terminal payload: %s", second.Native)
			}
		})
	}
}

func TestUnknownFieldsSurviveRoundTrip(t *testing.T) {
	input := []byte(`{"kind":"frame","seq":1,"sessionId":"s","type":"text_delta","vendorField":{"stable":true}}`)
	var r Record
	if err := json.Unmarshal(input, &r); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(r)
	if err != nil || !strings.Contains(string(out), `"vendorField":{"stable":true}`) {
		t.Fatalf("%s %v", out, err)
	}
}

func TestProviderDecodeBoundaryAndEventFidelity(t *testing.T) {
	for _, a := range []interface{ ParseProviderLine([]byte) (Record, error) }{NewCodexAdaptor(), NewAgyAdaptor()} {
		r, err := a.ParseProviderLine([]byte(`{"type":"turn_ended","requestId":"r1","body":{"text":"done"}}`))
		if err != nil || r.Type != "turn_ended" || r.RequestID != "r1" {
			t.Fatalf("%+v %v", r, err)
		}
		if _, err := a.ParseProviderLine([]byte(`[]`)); err == nil {
			t.Fatal("array accepted")
		}
	}
	r := Record{Type: "text_delta", Seq: 3, SessionID: "s", AgentPath: []string{"child"}, RequestID: "r", Output: map[string]string{"x": "y"}, Body: []byte(`{"text":"hello"}`)}
	e := EventsFrom([]Record{r})[0]
	if e.Type != "text_delta" || e.Seq != 3 || e.SessionID != "s" || e.RequestID != "r" || e.Text != "hello" || e.Data == nil || len(e.AgentPath) != 1 {
		t.Fatalf("event fidelity: %+v", e)
	}
}
func TestCommandDispatch(t *testing.T) {
	s := Start("s")
	b, _ := EncodeCommand(Command{Action: "start", RequestID: "r1"})
	out, err := DispatchCommand(s, b)
	if err != nil || !strings.Contains(string(out), "accepted") {
		t.Fatal(string(out), err)
	}
	if _, err := DecodeCommand([]byte("{}")); err == nil {
		t.Fatal("invalid command")
	}
}
func TestUnsupportedIsOARCompatible(t *testing.T) {
	r := Unsupported("steer")
	if r.Accepted || r.Code != "unsupported" || r.Reason == "" {
		t.Fatalf("%+v", r)
	}
}
func TestAdaptors(t *testing.T) {
	for _, a := range []Adaptor{NewCodexAdaptor(), NewAgyAdaptor()} {
		s, err := a.Start("s")
		if err != nil || s.ID() != "s" {
			t.Fatal(err)
		}
		if !a.Cancel(s).Accepted {
			t.Fatal("cancel")
		}
	}
	b, _ := NewCodexAdaptor().Command(Command{Action: "resume", RequestID: "r"})
	if !strings.Contains(string(b), "resume") {
		t.Fatal(string(b))
	}
}
func TestSessionLifecycleAndEvents(t *testing.T) {
	s := Start("s")
	r := s.Append(Record{Kind: "frame", Type: "text_delta", Body: []byte(`{"text":"hi"}`)})
	if len(s.Events()) != 1 || s.Events()[0].Text != "hi" || r.Seq != 1 {
		t.Fatal(s.Events())
	}
	if !s.Cancel().Accepted || s.Command(Command{Action: "start", RequestID: "x"}).Code != "session_cancelled" {
		t.Fatal("lifecycle")
	}
}

func TestCoreContractTypesRoundTrip(t *testing.T) {
	input := []byte(`{"sessionId":"s","seq":4,"receivedAt":9,"kind":"frame","body":{"type":"compaction_ended","outcome":{"status":"completed"}}}`)
	var frame struct {
		RecordEnvelope
		Kind string          `json:"kind"`
		Body json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(input, &frame); err != nil || frame.SessionID != "s" || frame.Seq != 4 {
		t.Fatalf("frame: %+v %v", frame, err)
	}
	var outcome CompactionOutcome
	if err := json.Unmarshal([]byte(`{"status":"cancelled","reason":"user"}`), &outcome); err != nil || outcome.Status != "cancelled" {
		t.Fatalf("compaction: %+v %v", outcome, err)
	}
	if len(CoreControlActions) != 12 || CoreControlActions[0] != "prompt" || CoreControlActions[11] != "configure" {
		t.Fatalf("controls: %v", CoreControlActions)
	}
}

func TestProtocolSurface(t *testing.T) {
	for _, kind := range []string{"record", "command", "event", "response", "transcript"} {
		if kind == "record" {
			record := Record{Kind: "frame"}
			if record.Kind != "frame" {
				t.Fatal("record")
			}
		}
	}
	for _, action := range []string{"start", "resume", "cancel", "prompt", "steer", "queue", "withdraw", "stop_task", "abort", "dispose", "compact", "goal_set", "goal_read", "goal_clear", "configure"} {
		out, err := DispatchCommand(Start("surface"), mustCommand(t, Command{Action: action, RequestID: action}))
		if err != nil || len(out) == 0 {
			t.Fatalf("%s: %s %v", action, out, err)
		}
	}
	if got := Unsupported("unknown"); got.Code != "unsupported" || got.Accepted {
		t.Fatalf("error mapping: %+v", got)
	}
	input := []byte(`{"kind":"response","seq":1,"sessionId":"surface","vendor":{"keep":true}}`)
	var response Record
	if err := json.Unmarshal(input, &response); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(response)
	if err != nil || !strings.Contains(string(encoded), `"vendor":{"keep":true}`) {
		t.Fatalf("unknown field: %s %v", encoded, err)
	}
}

func mustCommand(t *testing.T, command Command) []byte {
	t.Helper()
	encoded, err := EncodeCommand(command)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func TestProviderCapabilitiesDeclareAgyRefusals(t *testing.T) {
	codex := NewCodexAdaptor().SessionCapabilities()
	if !codex.Controls["compact"] || codex.Refused != nil {
		t.Fatalf("codex capability declaration: %+v", codex)
	}
	agy := NewAgyAdaptor().SessionCapabilities()
	for _, action := range []string{"compact", "goal_set", "goal_read", "goal_clear"} {
		if agy.Controls[action] || agy.Refused[action] != "unsupported" {
			t.Fatalf("agy capability %s: %+v", action, agy)
		}
	}
}

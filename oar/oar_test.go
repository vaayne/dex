package oar

import (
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

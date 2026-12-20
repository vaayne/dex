package oar

import (
	"encoding/json"
	"testing"
)

func TestCoreContractRoundTripPreservesFields(t *testing.T) {
	seq := int64(7)
	frame := Frame{
		RecordEnvelope: RecordEnvelope{SessionID: "s-1", AgentPath: []string{}, Seq: seq, ReceivedAt: 123},
		Kind:           "frame",
		Body:           FrameBody{Type: "turn/completed", Native: json.RawMessage(`{"native":true}`)},
	}
	data, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	var got Frame
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.SessionID != "s-1" || got.Seq != seq || got.Body.Type != "turn/completed" {
		t.Fatalf("frame round trip: %+v", got)
	}
	var record Record
	if err := json.Unmarshal([]byte(`{"kind":"frame","seq":1,"sessionId":"s","future":{"x":1}}`), &record); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(out, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["future"]; !ok {
		t.Fatalf("unknown field was dropped: %s", out)
	}
}

func TestCoreContractControlsAndFailures(t *testing.T) {
	for _, action := range CoreControlActions {
		if action == "" {
			t.Fatal("empty control action")
		}
	}
	caps := SessionCapabilities{
		QueueDurable: true,
		Attribution:  "attributed",
		Images:       true,
		Controls:     map[string]bool{"compact": true, "abort": true},
		Compaction:   &CompactionEvents{Started: "compaction_started", Ended: "compaction_ended"},
		Refused:      map[string]string{"goals": "unsupported"},
	}
	data, err := json.Marshal(caps)
	if err != nil {
		t.Fatal(err)
	}
	var got SessionCapabilities
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if !got.QueueDurable || !got.Controls["compact"] || got.Refused["goals"] != "unsupported" {
		t.Fatalf("capabilities round trip: %+v", got)
	}
	failure := FailedTurn{Kind: "failed", Failure: FailureRuntimeExited, Reason: "exit 2"}
	if failure.Failure != "runtime_exited" {
		t.Fatal(failure)
	}
}

func TestCoreContractWireFields(t *testing.T) {
	request := RequestBody{Kind: "prompt", Action: "prompt", Input: "hello", InputID: "input-1"}
	data, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"kind", "action", "input", "inputId"} {
		if _, ok := fields[name]; !ok {
			t.Fatalf("missing %s in %s", name, data)
		}
	}
	response := ResponseBody{Kind: "rejected", Code: "unsupported", Reason: "compact"}
	data, err = json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(data) {
		t.Fatalf("invalid response: %s", data)
	}
}

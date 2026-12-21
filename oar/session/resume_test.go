package session_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/runtime/codex"
)

func readFixtureLinesForResume(t *testing.T, name string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "testdata", "original", name))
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

func TestOriginalRecordStreamRoundTripAndResume(t *testing.T) {
	lines := readFixtureLinesForResume(t, "codex-steer-order.records.jsonl")
	if len(lines) != 117 {
		t.Fatalf("fixture lines = %d", len(lines))
	}
	var raws []contract.RawEvent
	var lastSeq int64
	frameEvents := map[string]int{}
	var requestKinds []string
	requestIDs := map[string]bool{}
	responseRequestIDs := map[string]bool{}
	sessionID := ""
	for i, line := range lines {
		var record contract.RawEvent
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("line %d: %v", i, err)
		}
		if record.Seq <= lastSeq {
			t.Fatalf("line %d seq %d <= %d", i, record.Seq, lastSeq)
		}
		lastSeq = record.Seq
		if sessionID == "" {
			sessionID = record.SessionID
		}
		if record.SessionID != sessionID {
			t.Fatalf("line %d session %q", i, record.SessionID)
		}
		if record.AgentPath == nil {
			t.Fatalf("line %d missing agentPath", i)
		}
		// Wire round trip of every original line is lossless.
		out, err := json.Marshal(record)
		if err != nil {
			t.Fatalf("marshal %d: %v", i, err)
		}
		if !reflect.DeepEqual(canonicalJSON(t, []byte(line)), canonicalJSON(t, out)) {
			t.Fatalf("round trip changed line %d:\n%s\n%s", i, line, out)
		}
		switch record.Kind {
		case contract.RecordKindFrame:
			var frame contract.Frame
			if err := json.Unmarshal(out, &frame); err != nil {
				t.Fatalf("frame %d: %v", i, err)
			}
			if frame.Body.Type == "" || frame.Body.Events == nil {
				t.Fatalf("frame %d incomplete: %+v", i, frame.Body)
			}
			for _, event := range frame.Body.Events {
				frameEvents[event.Kind]++
			}
		case contract.RecordKindRequest:
			var request contract.RequestRecord
			if err := json.Unmarshal(out, &request); err != nil {
				t.Fatalf("request %d: %v", i, err)
			}
			if request.Direction != contract.RequestToRuntime || request.ID == "" {
				t.Fatalf("request %d = %+v", i, request)
			}
			requestKinds = append(requestKinds, request.Body.Kind)
			requestIDs[request.ID] = true
		case contract.RecordKindResponse:
			var response contract.ResponseRecord
			if err := json.Unmarshal(out, &response); err != nil {
				t.Fatalf("response %d: %v", i, err)
			}
			if response.Body.Kind != "accepted" || response.Body.Native == nil {
				t.Fatalf("response %d = %+v", i, response.Body)
			}
			responseRequestIDs[response.RequestID] = true
		}
		raws = append(raws, record)
	}
	if frameEvents["text_delta"] != 67 || frameEvents["turn_ended"] != 1 || frameEvents["usage"] != 6 || frameEvents["user_message"] != 4 || frameEvents["model"] != 1 {
		t.Fatalf("original record event counts = %+v", frameEvents)
	}
	if strings.Join(requestKinds, ",") != "prompt,steer,steer,steer" {
		t.Fatalf("request kinds = %v", requestKinds)
	}
	for id := range responseRequestIDs {
		if !requestIDs[id] {
			t.Fatalf("response points at unknown request %s", id)
		}
	}
	// Resuming a Codex session over this original transcript keeps its identity
	// and continues seq after the last original record.
	resumed := codex.NewAdaptor().Resume(sessionID, "0.178.0", raws)
	if len(resumed.Transcript()) != len(raws) || len(resumed.Events()) == 0 {
		t.Fatalf("resume replay = %d records %d events", len(resumed.Transcript()), len(resumed.Events()))
	}
	foundTurnEnd := false
	for _, event := range resumed.Events() {
		if event.Kind == "turn_ended" && strings.Contains(string(event.Outcome), `"completed"`) {
			foundTurnEnd = true
		}
	}
	if !foundTurnEnd {
		t.Fatal("resumed events lost turn_ended")
	}
	next := resumed.Do(contract.ActionPrompt, contract.RequestBody{Input: "follow-up"})
	if next.Kind != "accepted" || next.Seq <= lastSeq {
		t.Fatalf("resume continuation = %+v (last seq %d)", next, lastSeq)
	}
}

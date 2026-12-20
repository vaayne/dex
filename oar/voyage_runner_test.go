package oar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOriginalRecordStreamRoundTripAndResume(t *testing.T) {
	lines := readFixtureLines(t, "codex-steer-order.records.jsonl")
	if len(lines) != 117 {
		t.Fatalf("fixture lines = %d", len(lines))
	}
	var raws []RawEvent
	var lastSeq int64
	frameEvents := map[string]int{}
	var requestKinds []string
	requestIDs := map[string]bool{}
	responseRequestIDs := map[string]bool{}
	sessionID := ""
	for i, line := range lines {
		var record RawEvent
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
		case RecordKindFrame:
			var frame Frame
			if err := json.Unmarshal(out, &frame); err != nil {
				t.Fatalf("frame %d: %v", i, err)
			}
			if frame.Body.Type == "" || frame.Body.Events == nil {
				t.Fatalf("frame %d incomplete: %+v", i, frame.Body)
			}
			for _, event := range frame.Body.Events {
				frameEvents[event.Kind]++
			}
		case RecordKindRequest:
			var request RequestRecord
			if err := json.Unmarshal(out, &request); err != nil {
				t.Fatalf("request %d: %v", i, err)
			}
			if request.Direction != RequestToRuntime || request.ID == "" {
				t.Fatalf("request %d = %+v", i, request)
			}
			requestKinds = append(requestKinds, request.Body.Kind)
			requestIDs[request.ID] = true
		case RecordKindResponse:
			var response ResponseRecord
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
	resumed := NewCodexAdaptor().Resume(sessionID, "0.178.0", raws)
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
	next := resumed.Do(ActionPrompt, RequestBody{Input: "follow-up"})
	if next.Kind != "accepted" || next.Seq <= lastSeq {
		t.Fatalf("resume continuation = %+v (last seq %d)", next, lastSeq)
	}
}

func TestRelayVoyageFromProviderJSONL(t *testing.T) {
	input, err := os.Open(filepath.Join("testdata", "original", "codex-tool-round.raw.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	var out bytes.Buffer
	if err := Relay(t.Context(), "codex", "/repo", "thread-relay", input, &out); err != nil {
		t.Fatal(err)
	}
	header, records, reason, err := ReadVoyage(bytes.NewReader(out.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if header.Runtime != "codex" || header.CWD != "/repo" || header.SessionID != "thread-relay" || reason != "completed" {
		t.Fatalf("header=%+v reason=%q", header, reason)
	}
	if len(records) != 41 {
		t.Fatalf("records = %d", len(records))
	}
	var lastSeq int64
	for _, record := range records {
		if record.Seq <= lastSeq || record.SessionID != "thread-relay" || record.Kind != "frame" || record.Type == "" {
			t.Fatalf("record = %+v", record)
		}
		lastSeq = record.Seq
		var body FrameBody
		if err := json.Unmarshal(record.Body, &body); err != nil || body.Type != record.Type || body.Events == nil {
			t.Fatalf("frame body = %+v (%v)", body, err)
		}
	}
}

func TestReadVoyageRejectsInvalidStreams(t *testing.T) {
	header := `{"kind":"header","format":"oar-voyage/3","runtime":"codex","cwd":"/r","sessionId":"s","startedAt":1,"recorder":"t"}`
	cases := map[string]string{
		"empty":            "",
		"bad header":       `{"kind":"header","format":"oar-voyage/2","runtime":"codex","cwd":"/r","sessionId":"s","startedAt":1,"recorder":"t"}` + "\n",
		"truncated":        header + "\n",
		"seq duplicated":   header + "\n" + `{"kind":"record","record":{"kind":"frame","seq":1,"sessionId":"s"}}` + "\n" + `{"kind":"record","record":{"kind":"frame","seq":1,"sessionId":"s"}}` + "\n" + `{"kind":"end","at":1}` + "\n",
		"session mismatch": header + "\n" + `{"kind":"record","record":{"kind":"frame","seq":1,"sessionId":"other"}}` + "\n" + `{"kind":"end","at":1}` + "\n",
		"line after end":   header + "\n" + `{"kind":"end","at":1}` + "\n" + `{"kind":"record","record":{"kind":"frame","seq":1,"sessionId":"s"}}` + "\n",
		"unknown kind":     header + "\n" + `{"kind":"mystery"}` + "\n",
	}
	for name, stream := range cases {
		if _, _, _, err := ReadVoyage(strings.NewReader(stream)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	valid := header + "\n" + `{"kind":"record","record":{"kind":"frame","seq":2,"sessionId":"s","receivedAt":3,"type":"text_delta","body":{"text":"hi"},"vendorField":true}}` + "\n" + `{"kind":"end","at":4,"reason":"completed"}` + "\n"
	_, records, reason, err := ReadVoyage(strings.NewReader(valid))
	if err != nil || len(records) != 1 || reason != "completed" || records[0].Extra["vendorField"] == nil {
		t.Fatalf("valid voyage: %+v reason=%q err=%v", records, reason, err)
	}
}

func TestRelayRejectsMalformedProviderLine(t *testing.T) {
	var out bytes.Buffer
	if err := Relay(t.Context(), "codex", "/r", "s", strings.NewReader("[1,2]\n"), &out); err == nil {
		t.Fatal("array provider line accepted")
	}
	if err := Relay(t.Context(), "agy", "/r", "s", strings.NewReader("not-json\n"), &out); err == nil {
		t.Fatal("malformed provider line accepted")
	}
}

func TestExitStatusMapping(t *testing.T) {
	if ExitStatus(nil) != "success" {
		t.Fatal(ExitStatus(nil))
	}
	if got := ExitStatus(errors.New("boom")); !strings.HasPrefix(got, "error_") {
		t.Fatalf("error status = %q", got)
	}
}

func writeExecutable(t *testing.T, dir, name, script string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDetectReportsVersionsCapabilitiesAndDeclarations(t *testing.T) {
	dir := t.TempDir()
	writeExecutable(t, dir, "codex", "#!/bin/sh\necho 'codex-cli 0.178.0'\n")
	writeExecutable(t, dir, "agy", "#!/bin/sh\necho '1.5.32'\n")
	t.Setenv("PATH", dir)
	runtimes, err := Detect(t.Context())
	if err != nil || len(runtimes) != 2 {
		t.Fatalf("detect = %+v %v", runtimes, err)
	}
	codex, agy := runtimes[0], runtimes[1]
	if codex.ID != "codex" || codex.Version != "0.178.0" || !codex.Available || codex.Command != filepath.Join(dir, "codex") {
		t.Fatalf("codex runtime = %+v", codex)
	}
	if codex.SessionCapabilities == nil || codex.SessionCapabilities.Attribution != AttributionNested || !codex.SessionCapabilities.Queue.Durable {
		t.Fatalf("codex session capabilities = %+v", codex.SessionCapabilities)
	}
	if codex.Declaration == nil || codex.Declaration.ManualCompaction == nil || codex.Declaration.ManualCompaction.Kind != "supported" || codex.Declaration.ManualCompaction.ActiveTurn != "reject" {
		t.Fatalf("codex declaration = %+v", codex.Declaration)
	}
	if !contains(codex.Capabilities, "compact") || !contains(codex.Capabilities, "goal_set") {
		t.Fatalf("codex capabilities = %v", codex.Capabilities)
	}
	if agy.ID != "agy" || agy.Version != "1.5.32" || agy.SessionCapabilities == nil || agy.SessionCapabilities.Attribution != AttributionOpaque || agy.SessionCapabilities.Queue.Durable {
		t.Fatalf("agy runtime = %+v", agy)
	}
	if agy.Declaration == nil || agy.Declaration.ManualCompaction == nil || agy.Declaration.ManualCompaction.Kind != "unsupported" || agy.Declaration.ManualCompaction.Reason == "" {
		t.Fatalf("agy declaration = %+v", agy.Declaration)
	}
	if contains(agy.Capabilities, "compact") || contains(agy.Capabilities, "goal_set") || contains(agy.Capabilities, "goal_read") || contains(agy.Capabilities, "goal_clear") || contains(agy.Capabilities, "stop_task") {
		t.Fatalf("agy capabilities = %v", agy.Capabilities)
	}
	if !contains(agy.Capabilities, "steer") || !contains(agy.Capabilities, "queue") {
		t.Fatalf("agy capabilities missing steer/queue: %v", agy.Capabilities)
	}
}

func contains(values []string, want string) bool {
	return slices.Contains(values, want)
}

func TestStartProcessValidationAndLifecycle(t *testing.T) {
	dir := t.TempDir()
	codex := writeExecutable(t, dir, "codex", "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'codex-cli 0.178.0'; exit 0; fi\nprintf 'arg:%s\\n' \"$@\"\nprintf 'cwd:%s\\n' \"$PWD\"\necho diag >&2\nexit 7\n")
	t.Setenv("PATH", dir)
	if _, err := StartProcess(t.Context(), CommandSpec{Runtime: "other"}); err == nil {
		t.Fatal("unknown runtime accepted")
	}
	if _, err := StartProcess(t.Context(), CommandSpec{Runtime: "codex", Command: "/bin/sh"}); err == nil {
		t.Fatal("mismatched command accepted")
	}
	if _, err := StartProcess(t.Context(), CommandSpec{Runtime: "codex", Command: codex, Args: []string{"a\x00b"}}); err == nil {
		t.Fatal("NUL argument accepted")
	}
	proc, err := StartProcess(t.Context(), CommandSpec{Runtime: "codex", Command: codex, Args: []string{"--flag", "value"}, CWD: dir, Env: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	out, err := readAll(proc.Stdout)
	if err != nil {
		t.Fatal(err)
	}
	diag, err := readAll(proc.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	exitCode, waitErr := proc.Wait()
	if exitCode != 7 || waitErr == nil {
		t.Fatalf("exit code = %d err=%v", exitCode, waitErr)
	}
	text := string(out)
	if !strings.Contains(text, "arg:--flag\narg:value") || !strings.Contains(text, "cwd:"+resolveDir(t, dir)) {
		t.Fatalf("stdout = %q", text)
	}
	if strings.TrimSpace(string(diag)) != "diag" {
		t.Fatalf("stderr = %q", diag)
	}
	if got := ExitStatus(waitErr); got != "exit_7" {
		t.Fatalf("ExitStatus = %q", got)
	}
	// Context cancellation stops a long-running provider.
	sleepCodex := writeExecutable(t, dir, "codex", "#!/bin/sh\nsleep 30\n")
	ctx, cancel := context.WithCancel(t.Context())
	proc, err = StartProcess(ctx, CommandSpec{Runtime: "codex", Command: sleepCodex, CWD: dir})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	done := make(chan struct{})
	go func() {
		_, _ = proc.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("process did not stop after cancellation")
	}
}

func readAll(r interface{ Read([]byte) (int, error) }) ([]byte, error) {
	return io.ReadAll(r)
}

func resolveDir(t *testing.T, dir string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return dir
	}
	return resolved
}

func TestDispatchCommandUsesControlSemantics(t *testing.T) {
	session := Start("s-1")
	line, err := DispatchCommand(session, []byte(`{"action":"prompt","requestId":"r-1","input":"hello"}`))
	if err != nil || !strings.Contains(string(line), `"accepted":true`) {
		t.Fatalf("dispatch prompt = %s (%v)", line, err)
	}
	if _, err := DecodeCommand([]byte(`{}`)); err == nil {
		t.Fatal("invalid command accepted")
	}
	bad, err := DispatchCommand(session, []byte(`{"action":"mystery","requestId":"r-2"}`))
	if err != nil || !strings.Contains(string(bad), `"code":"unsupported"`) {
		t.Fatalf("unknown action = %s (%v)", bad, err)
	}
	unsupported := Unsupported("steer")
	if unsupported.Accepted || unsupported.Code != "unsupported" || unsupported.Reason == "" {
		t.Fatalf("unsupported = %+v", unsupported)
	}
}

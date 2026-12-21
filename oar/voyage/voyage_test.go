package voyage

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/oar/contract"
)

func TestRelayVoyageFromProviderJSONL(t *testing.T) {
	input, err := os.Open(filepath.Join("..", "testdata", "original", "codex-tool-round.raw.jsonl"))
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
		var body contract.FrameBody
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

package session

import (
	"encoding/json/v2"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/change"
)

func TestUserCanTraceArtifactCallsWithoutFileDetails(t *testing.T) {
	// Given one request with distinct calls. Capture the process logger exclusively.
	r := startNative(t, "echo")
	id, call := taskParent(t, r)
	store := artifact.New(r.dir, r.bots.ReadWorkspaceFile)
	store.Changes = &change.Broker{}
	if err := store.Start(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(r.dir, "agents", "bot", "workspace")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "private.txt"), []byte("private body"), 0600); err != nil {
		t.Fatal(err)
	}
	var buf sessionLogBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	defer slog.SetDefault(old)
	// When eligibility fails, a path is rejected, a target is invalid, or the response is lost.
	calls := []struct{ key, path, target, stage, kind, result string }{
		{"private-call1", "private.txt", "", "caller", "relative", "not_committed"},
		{"private-call2", "/private.txt", "", "path", "absolute", "not_committed"},
		{"", "private.txt", "private-id", "target", "relative", "not_committed"},
		{"", "private.txt", "", "commit", "relative", "committed"},
	}
	for i, tc := range calls {
		if i == 1 {
			r.service.ConfigureArtifacts(store)
		}
		call.Key = tc.key
		_, err := r.service.ToolArtifactPublish(t.Context(), call, ArtifactPublishArgs{Path: tc.path, ArtifactID: tc.target})
		if (err == nil) != (tc.result == "committed") || err != nil && strings.Contains(err.Error(), "private") {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	// Then the source Session can recover v1 and each call has one safe terminal event.
	rows, err := r.service.ToolArtifactList(t.Context(), call, ArtifactListArgs{SessionID: id})
	if err != nil || len(rows) != 1 || rows[0].Version != 1 || rows[0].Size != 12 || rows[0].URL != artifact.VersionURL(rows[0].ID, 1) {
		t.Fatalf("list: %+v %v", rows, err)
	}
	seen := map[string]bool{}
	for line := range strings.SplitSeq(buf.String(), "\n") {
		var event map[string]any
		if line == "" {
			continue
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if event["msg"] != "artifact_publish" {
			continue
		}
		key, _ := event["call_id"].(string)
		i := len(seen)
		if i >= len(calls) || key == "" || seen[key] || strings.Contains(line, "private") || strings.Contains(line, "source") {
			t.Fatalf("duplicate, missing or unsafe call identifier: %s", line)
		}
		want := calls[i]
		if event["stage"] != want.stage || event["directory"] != "Bot workspace" || event["path_kind"] != want.kind || event["result"] != want.result {
			t.Fatalf("unexpected event: %s", line)
		}
		seen[key] = true
	}
	if len(seen) != len(calls) {
		t.Errorf("got %d terminal events, want %d", len(seen), len(calls))
	}
}

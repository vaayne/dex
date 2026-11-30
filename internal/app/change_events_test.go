package app_test

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/api"
)

func TestUserReceivesCacheInvalidations(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	d := startDex(t, data, "")
	// Given a connected UI and a legacy Task reader.
	stream, disconnect := openTestSSE(t, d, "/api/events/stream")
	if frame := readTestSSE(t, stream); frame != "event: ready\ndata: {}" {
		t.Fatalf("initial frame = %q", frame)
	}
	legacy, closeLegacy := openTestSSE(t, d, "/api/tasks/events")
	defer closeLegacy()
	if frame := readTestSSE(t, legacy); !strings.Contains(frame, "\nevent: task_ready\n") {
		t.Fatalf("legacy initial frame = %q", frame)
	}
	want := func(topic string) {
		t.Helper()
		for {
			frame := readTestSSE(t, stream)
			payload, ok := strings.CutPrefix(frame, "event: invalidate\ndata: ")
			if !ok {
				t.Fatalf("unexpected frame: %q", frame)
			}
			var event struct {
				Topics []string `json:"topics"`
			}
			if err := json.Unmarshal([]byte(payload), &event); err != nil {
				t.Fatal(err)
			}
			if slices.Contains(event.Topics, topic) {
				return
			}
		}
	}

	// When real mutations commit, each affected cache receives its topic.
	d.setModel(t, "echo")
	want("bots")
	session := d.newSession(t).ID
	want("sessions")

	secret := strings.Repeat("h", 40)
	d.must(t, http.MethodPut, "/api/plugins/github/webhooks/10", map[string]any{"secret": secret, "holdUnmatched": true}, nil, http.StatusNoContent)
	deliverGitHub(t, d, secret, "change-stream-hold", "issues", `{"action":"opened","repository":{"id":10},"issue":{"id":17,"number":1,"user":{"login":"maintainer"},"author_association":"MEMBER","title":"Held issue","created_at":"2026-11-21T02:00:00Z"}}`)
	want("board")
	var held api.ListHeldEvents200JSONResponse
	d.must(t, http.MethodGet, "/api/events/held", nil, &held)
	if len(held.Events) != 1 {
		t.Fatalf("expected one committed hold, got %+v", held.Events)
	}
	d.must(t, http.MethodPost, "/api/events/held/"+held.Events[0].Id+"/dismiss", nil, nil, http.StatusNoContent)
	want("board")

	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"assigneeBotId": "default", "title": "Check SSE"}, &task, http.StatusCreated)
	want("board")
	if frame := readTestSSE(t, legacy); !strings.Contains(frame, "\nevent: task_entry\n") || !strings.Contains(frame, task.Id) {
		t.Fatalf("legacy Task entry = %q", frame)
	}

	source := filepath.Join(data, "agents", "default", "workspace", "report.md")
	if err := os.MkdirAll(filepath.Dir(source), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("report"), 0o600); err != nil {
		t.Fatal(err)
	}
	deliverArtifact(t, d, session, "report.md")
	want("artifacts")
	d.must(t, http.MethodDelete, artifactPath("default", "report.md"), nil, nil)
	want("artifacts")

	// Then a reconnect gets a fresh ready frame without a replay cursor.
	disconnect()
	d.newSession(t)
	stream, disconnect = openTestSSE(t, d, "/api/events/stream")
	defer disconnect()
	if frame := readTestSSE(t, stream); frame != "event: ready\ndata: {}" {
		t.Fatalf("reconnect frame = %q", frame)
	}
}

func openTestSSE(t *testing.T, d *dex, path string) (*bufio.Scanner, func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := d.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	closeStream := func() { cancel(); _ = resp.Body.Close() }
	t.Cleanup(closeStream)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("%s: status=%d content-type=%q body=%s", path, resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	return bufio.NewScanner(resp.Body), closeStream
}

func readTestSSE(t *testing.T, stream *bufio.Scanner) string {
	t.Helper()
	var lines []string
	for stream.Scan() {
		line := stream.Text()
		if line == "" && len(lines) != 0 {
			return strings.Join(lines, "\n")
		}
		if line != "" && !strings.HasPrefix(line, ":") {
			lines = append(lines, line)
		}
	}
	t.Fatalf("stream ended before next frame: %v", stream.Err())
	return ""
}

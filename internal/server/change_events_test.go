package server

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/change"
)

func TestStreamChangesCoalescesBurstPublishes(t *testing.T) {
	t.Parallel()
	var broker change.Broker
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stream := changeStream{ctx: r.Context(), broker: &broker}
		_ = stream.VisitStreamChangesResponse(w)
	}))
	defer srv.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()

	scanner := bufio.NewScanner(res.Body)
	readFrame := func() string {
		t.Helper()
		var lines []string
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" && len(lines) > 0 {
				return strings.Join(lines, "\n")
			}
			if line != "" && !strings.HasPrefix(line, ":") {
				lines = append(lines, line)
			}
		}
		t.Fatalf("stream ended early: %v", scanner.Err())
		return ""
	}
	if frame := readFrame(); frame != "event: ready\ndata: {}" {
		t.Fatalf("initial frame = %q", frame)
	}

	// Publish several distinct bursts spaced well inside the coalescing window.
	broker.Publish(change.TopicBoard)
	time.Sleep(20 * time.Millisecond)
	broker.Publish(change.TopicSessions)
	time.Sleep(20 * time.Millisecond)
	broker.Publish(change.TopicBots)

	frame := readFrame()
	payload, ok := strings.CutPrefix(frame, "event: invalidate\ndata: ")
	if !ok {
		t.Fatalf("expected invalidate frame, got %q", frame)
	}
	var event struct {
		Topics []string `json:"topics"`
	}
	if err := json.Unmarshal([]byte(payload), &event); err != nil {
		t.Fatal(err)
	}
	want := []string{"board", "bots", "sessions"}
	if !slices.Equal(event.Topics, want) {
		t.Fatalf("first invalidate topics = %v, want coalesced %v", event.Topics, want)
	}
}

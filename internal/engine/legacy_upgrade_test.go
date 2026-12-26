package engine

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/vaayne/dex/internal/ai"
)

func TestUserLegacyEngineHistoryAndRequestRetry(t *testing.T) {
	t.Parallel()
	// Given SQLite created by the original Dex engine at 4aed470e.
	fixture := os.Getenv("DEX_LEGACY_ENGINE_FIXTURE")
	if fixture == "" {
		t.Skip("set DEX_LEGACY_ENGINE_FIXTURE to the SQLite baseline from 4aed470e")
	}
	encoded, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	config := Config{DataDir: t.TempDir(), Home: t.TempDir()}
	ref := Ref{BotID: "fixture", ID: 2}
	path := filepath.Join(config.DataDir, "agents", ref.BotID, "state.sqlite")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}

	// When Dex opens the old Ref and retries the original requests.
	bots := coreEngine(t, config)
	var executions atomic.Int64
	provider := *bots.Catalog.Models.GetProvider("faux")
	stream := provider.StreamSimple
	provider.StreamSimple = func(ctx context.Context, model *ai.Model, request ai.TranscriptContext, options ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		executions.Add(1)
		return stream(ctx, model, request, options)
	}
	bots.Catalog.Models.SetProvider(&provider)
	history := func() History {
		t.Helper()
		h, err := bots.History(t.Context(), ref, math.MaxInt64, 100)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	before := history()
	type item struct {
		kind, text string
		entryID    int64
	}
	want := []item{
		{"user", "fixture first message", 8},
		{"assistant", "echo: fixture first message", 12},
		{"user", "fixture second message", 13},
		{"assistant", "echo: fixture second message", 16},
	}
	if len(before.Items) != len(want) {
		t.Fatalf("legacy history: %+v", before.Items)
	}
	for i, expected := range want {
		actual := before.Items[i]
		if (item{actual.Kind, actual.Text, actual.EntryID}) != expected {
			t.Fatalf("legacy history item %d: %+v, want %+v", i, actual, expected)
		}
	}
	if before.Items[0].ID != "legacy-request-1" || before.Items[2].ID != "legacy-request-2" {
		t.Fatalf("legacy history lost request IDs: %+v", before.Items)
	}
	attempts := []struct {
		request, message       string
		submissionID, answerID int64
	}{
		{"legacy-request-1", "fixture first message", 9, 12},
		{"legacy-request-2", "fixture second message", 14, 16},
	}
	// Then the retries keep the original receipts and do not append another turn.
	for _, attempt := range attempts {
		replay := coreSubmit(t, bots, ref, attempt.request, attempt.message, "echo")
		got := coreWait(t, replay)
		want := Outcome{
			Status: "done", Answer: "echo: " + attempt.message, AnswerID: attempt.answerID,
			RunInputIDs: []string{attempt.request},
		}
		if replay.ID != attempt.submissionID || !got.Equal(want) {
			t.Fatalf("replayed %s: submission %d, outcome %+v", attempt.request, replay.ID, got)
		}
	}
	if after := history(); !reflect.DeepEqual(after, before) {
		t.Fatalf("retry changed history: got %+v, want %+v", after, before)
	}
	if got := executions.Load(); got != 0 {
		t.Fatalf("retries made %d model requests, want zero", got)
	}
	fresh := coreSubmit(t, bots, ref, "after-upgrade", "fixture after upgrade", "echo")
	outcome := coreWait(t, fresh)
	if fresh.ID <= 16 || outcome.Status != "done" || outcome.Answer != "echo: fixture after upgrade" {
		t.Fatalf("new submission %d after upgrade: %+v", fresh.ID, outcome)
	}
	if got := executions.Load(); got != 1 {
		t.Fatalf("fresh input made %d model requests, want one", got)
	}
	after := history()
	if len(after.Items) != 6 || !reflect.DeepEqual(after.Items[:4], before.Items) {
		t.Fatalf("new submission changed legacy history: %+v", after)
	}
}

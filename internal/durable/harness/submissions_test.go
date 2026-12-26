package harness

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/ai"
	"github.com/vaayne/dex/internal/durable"
	"github.com/vaayne/dex/internal/durable/storage/sqlite"
)

func TestUserQueuedSubmissionCanBeWithdrawnAndRetried(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	store, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(ctx)
	if _, err := store.Commit(ctx, [][]durable.StorageWrite{{
		durable.ConversationWrite{Value: durable.ConversationRecord{ID: durable.RootConversationID}},
	}}, nil); err != nil {
		t.Fatal(err)
	}
	session, err := durable.OpenSession(ctx, store, durable.SessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close(ctx)
	conversation := durable.RootConversationID
	firstDraft := durable.SubmissionDraft{
		RequestID: new("first"), Type: durable.SubmissionTypeInput, Content: ai.UserText("first"),
	}
	queuedDraft := durable.SubmissionDraft{
		RequestID: new("queued"), Type: durable.SubmissionTypeInput, Content: ai.UserText("queued"),
		WhenBusy: durable.WhenBusyFollowUp,
	}
	submit := func(session *durable.Session, draft durable.SubmissionDraft) durable.SubmissionID {
		t.Helper()
		var id durable.SubmissionID
		if err := session.Commit(ctx, func(tx durable.Tx) error {
			var err error
			id, err = admitSubmission(tx, conversation, draft, float64(time.Now().UnixMilli()), QueueModes{})
			return err
		}, durable.CommitOptions{}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	first, queued := submit(session, firstDraft), submit(session, queuedDraft)
	record, err := store.Submission(ctx, queued)
	if err != nil || record == nil || record.Status != durable.SubmissionQueued || record.Entry != nil {
		t.Fatalf("follow-up = %+v, %v", record, err)
	}
	if err := session.Commit(ctx, func(tx durable.Tx) error {
		outcome, err := abortSubmission(tx, queued, &conversation)
		if outcome != durable.SubmissionAborted {
			t.Errorf("withdrawal = %s", outcome)
		}
		return err
	}, durable.CommitOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := session.Close(ctx); err != nil {
		t.Fatal(err)
	}

	reopened, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close(ctx)
	resumed, err := durable.OpenSession(ctx, reopened, durable.SessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close(ctx)
	if retry := submit(resumed, firstDraft); retry != first {
		t.Fatalf("first request replay returned %d, want %d", retry, first)
	}
	if retry := submit(resumed, queuedDraft); retry != queued {
		t.Fatalf("withdrawn request replay returned %d, want %d", retry, queued)
	}
	record, err = reopened.Submission(ctx, queued)
	if err != nil || record == nil || record.Status != durable.SubmissionUnanswered || record.Reason == nil || *record.Reason != "aborted" {
		t.Fatalf("withdrawn request = %+v, %v", record, err)
	}
	entries, err := reopened.ScanEntries(ctx, durable.EntryQuery{ConversationID: conversation}, 10, nil)
	if err != nil || len(entries.Items) != 1 {
		t.Fatalf("history after replay = %+v, %v", entries, err)
	}
	tasks, err := reopened.ScanTasks(ctx, durable.TaskQuery{ConversationID: &conversation}, 10, nil)
	if err != nil || len(tasks.Items) != 1 {
		t.Fatalf("generation tasks after replay = %+v, %v", tasks, err)
	}
}

func TestUserAdmissionReusesOldRequestIDs(t *testing.T) {
	t.Parallel()
	fixture := os.Getenv("DEX_LEGACY_ENGINE_FIXTURE")
	if fixture == "" {
		t.Skip("set DEX_LEGACY_ENGINE_FIXTURE to the T-211 legacy database")
	}
	raw, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "state.sqlite")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	store, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(ctx)
	writes := 0
	session, err := durable.OpenSession(ctx, store, durable.SessionOptions{ObserveCommit: func(durable.SessionCommit) { writes++ }})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close(ctx)

	for i, request := range []string{"legacy-request-1", "legacy-request-2"} {
		var got durable.SubmissionID
		err := session.Commit(ctx, func(tx durable.Tx) error {
			var err error
			got, err = admitSubmission(tx, 2, durable.SubmissionDraft{
				RequestID: &request, Type: durable.SubmissionTypeInput, Content: ai.UserText("retry"),
			}, float64(time.Now().UnixMilli()), QueueModes{})
			return err
		}, durable.CommitOptions{})
		if want := []durable.SubmissionID{9, 14}[i]; err != nil || got != want {
			t.Fatalf("retry %s = %d, %v; want %d", request, got, err, want)
		}
	}
	if writes != 0 {
		t.Fatalf("old requests produced %d commits", writes)
	}
}

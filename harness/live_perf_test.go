package harness_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

func TestUserLiveDocCheckpointsOnlyWhenIdle(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "live-checkpoint.sqlite")
	store, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	h, err := harness.OpenHarness(ctx, store, harness.Options{
		SetTimer: func(time.Duration, func()) func() { return func() {} },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(context.WithoutCancel(ctx))

	conv, err := h.CreateConversation(ctx, harness.ConversationCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}

	for i := range 25 {
		msg := &ai.AssistantMessage{
			StopReason: ai.StopReasonPending,
			Content:    []ai.AssistantContentBlock{ai.TextContent{Text: fmt.Sprintf("stream-%d", i)}},
		}
		raw, err := durable.ToJSONValue(harness.LiveGeneration{Attempt: 1, Message: msg})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conv.Commit(ctx, func(tx durable.Tx) (any, error) {
			live, err := durable.TxDoc(tx, harness.LiveDoc, conv.ID())
			if err != nil {
				return nil, err
			}
			return nil, live.Set("generation", raw)
		}); err != nil {
			t.Fatal(err)
		}
	}

	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var liveDocID int64
	if err := db.QueryRowContext(ctx, "SELECT id FROM documents WHERE kind = 'pi.live' AND owner_id = ? AND retired_at IS NULL", conv.ID()).Scan(&liveDocID); err != nil {
		t.Fatal(err)
	}
	var revCount int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM document_revisions WHERE document_id = ?", liveDocID).Scan(&revCount); err != nil {
		t.Fatal(err)
	}
	if revCount != 25 {
		t.Fatalf("pi.live revision count after 25 generation updates = %d, want 25", revCount)
	}

	for i := range 40 {
		output := fmt.Sprintf("line-%d", i)
		slots, err := durable.ToJSONValue([]harness.ToolSlot{{
			CallID: "c1", Name: "bash", Status: harness.ToolSlotRunning, Output: &output,
		}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conv.Commit(ctx, func(tx durable.Tx) (any, error) {
			live, err := durable.TxDoc(tx, harness.LiveDoc, conv.ID())
			if err != nil {
				return nil, err
			}
			if err := live.Delete("generation"); err != nil {
				return nil, err
			}
			key := "tools"
			if i >= 20 {
				key = "nestedTools"
			}
			if err := live.Set(key, slots); err != nil {
				return nil, err
			}
			if i >= 20 {
				return nil, live.Delete("tools")
			}
			return nil, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	stored, err := store.Document(ctx, durable.DocumentID(liveDocID), durable.CurrentDocumentPoint)
	if err != nil || stored == nil {
		t.Fatalf("store.Document = %+v, %v", stored, err)
	}
	if stored.DeltasSinceBase != 64 {
		t.Fatalf("active tool deltas = %d, want 64", stored.DeltasSinceBase)
	}
	if _, err := conv.Commit(ctx, func(tx durable.Tx) (any, error) {
		live, err := durable.TxDoc(tx, harness.LiveDoc, conv.ID())
		if err != nil {
			return nil, err
		}
		return nil, live.Delete("nestedTools")
	}); err != nil {
		t.Fatal(err)
	}
	stored, err = store.Document(ctx, durable.DocumentID(liveDocID), durable.CurrentDocumentPoint)
	if err != nil || stored == nil || stored.DeltasSinceBase != 0 {
		t.Fatalf("idle = %+v, %v", stored, err)
	}
}

func TestUserDeferredLiveUpdateDoesNotWakeOtherConversationOrTaskGraph(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "scoped-watch.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	h, err := harness.OpenHarness(ctx, store, harness.Options{
		SetTimer: func(time.Duration, func()) func() { return func() {} },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(context.WithoutCancel(ctx))

	convA, err := h.CreateConversation(ctx, harness.ConversationCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	convB, err := h.CreateConversation(ctx, harness.ConversationCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// Ensure both LiveDocs exist before watching so the deferred commit is an update.
	for _, conv := range []harness.Conversation{convA, convB} {
		if _, err := conv.Commit(ctx, func(tx durable.Tx) (any, error) {
			_, err := durable.TxDoc(tx, harness.LiveDoc, conv.ID())
			return nil, err
		}); err != nil {
			t.Fatal(err)
		}
	}

	watchA, err := convA.Watch(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer watchA.Close()
	watchB, err := convB.Watch(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer watchB.Close()
	graphWatch, err := h.WatchTaskGraph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer graphWatch.Close()

	raw, err := durable.ToJSONValue(harness.LiveGeneration{
		Attempt: 1,
		Message: &ai.AssistantMessage{
			StopReason: ai.StopReasonPending,
			Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "hello"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := convA.Commit(ctx, func(tx durable.Tx) (any, error) {
		live, err := durable.TxDoc(tx, harness.LiveDoc, convA.ID())
		if err != nil {
			return nil, err
		}
		return nil, live.Set("generation", raw)
	}, durable.CommitOptions{Persistence: durable.PersistDeferred}); err != nil {
		t.Fatal(err)
	}

	select {
	case <-watchA.Changes:
	case <-time.After(2 * time.Second):
		t.Fatal("conversation A watch did not receive deferred pi.live update")
	}
	select {
	case <-watchB.Changes:
		t.Fatal("conversation B watch was woken by deferred update to conversation A")
	case <-graphWatch.Changes:
		t.Fatal("task graph watch was woken by deferred pi.live update")
	case <-time.After(150 * time.Millisecond):
	}
}

package sqlite_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

type failingStore struct {
	durable.Storage
	after bool
	err   error
}

func (s failingStore) Commit(ctx context.Context, batches [][]durable.StorageWrite, receive func(int, durable.Seq)) (durable.CommitResult, error) {
	if !s.after {
		return durable.CommitResult{}, s.err
	}
	result, err := s.Storage.Commit(ctx, batches, receive)
	if err != nil {
		return result, err
	}
	return result, s.err
}

func TestUserSessionPublishesOnlyConfirmedBatches(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"before receipt", "after receipt"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "state.sqlite")
			ctx := t.Context()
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
			cause := errors.New("injected storage error")
			persisted := name == "after receipt"
			var published []durable.Seq
			session, err := durable.OpenSession(ctx, failingStore{Storage: store, after: persisted, err: cause}, durable.SessionOptions{
				ObserveCommit: func(event durable.SessionCommit) { published = append(published, event.Seq) },
			})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close(ctx)
			write := func(tx durable.Tx) error {
				_, err := tx.AppendEntry(durable.RootConversationID, durable.EntryDraft{Kind: "note"})
				return err
			}
			if err := session.Commit(ctx, write, durable.CommitOptions{}); !errors.Is(err, cause) {
				t.Fatalf("commit error = %v, want the original storage error", err)
			}
			var want []durable.Seq
			if persisted {
				want = []durable.Seq{2}
			}
			if !slices.Equal(published, want) {
				t.Fatalf("published = %v, want %v", published, want)
			}
			if err := session.Commit(ctx, write, durable.CommitOptions{}); !errors.Is(err, cause) {
				t.Fatalf("next commit error = %v, want a session failure wrapping the storage error", err)
			} else if _, ok := errors.AsType[*durable.SessionFailedError](err); !ok {
				t.Fatalf("next commit error = %T, want *durable.SessionFailed", err)
			}
			if err := session.Close(ctx); err != nil {
				t.Fatal(err)
			}
			reopened, err := sqlite.Open(ctx, path, sqlite.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close(ctx)
			page, err := reopened.ScanEntries(ctx, durable.EntryQuery{ConversationID: durable.RootConversationID}, 2, nil)
			if err != nil || len(page.Items) != len(want) {
				t.Fatalf("reopened entries = %+v, %v", page, err)
			}
		})
	}
}

func TestUserDeferredProgressIsVisibleBeforeStorage(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "state.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(ctx)
	if _, err := store.Commit(ctx, [][]durable.StorageWrite{{
		durable.ConversationWrite{Value: durable.ConversationRecord{ID: durable.RootConversationID}},
	}}, nil); err != nil {
		t.Fatal(err)
	}
	var receipts []durable.Seq
	changes := 0
	session, err := durable.OpenSession(ctx, store, durable.SessionOptions{
		ObserveCommit: func(event durable.SessionCommit) { receipts = append(receipts, event.Seq) },
		OnChange:      func() { changes++ },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close(ctx)
	root := durable.RootConversationID
	doc := durable.DefineDoc(durable.DocDefinition[durable.JSONObject]{
		Kind: "progress", Version: 1,
		History: durable.HistoryLatest, Fork: durable.ForkInitial,
		Initial: func() durable.JSONObject { return durable.JSONObject{"output": ""} },
	})
	address := durable.DocumentAddress{Kind: "progress", Scope: durable.DocumentRecordScope{Kind: durable.ScopeConversation, ConversationID: root}}
	if err := session.Commit(ctx, func(tx durable.Tx) error {
		_, err := durable.TxDoc(tx, doc, root)
		return err
	}, durable.CommitOptions{}); err != nil {
		t.Fatal(err)
	}
	beforeChanges := changes
	if err := session.Commit(ctx, func(tx durable.Tx) error {
		value, err := durable.TxDoc(tx, doc, root)
		if err != nil {
			return err
		}
		return value.Set("output", "partial")
	}, durable.CommitOptions{Persistence: durable.PersistDeferred}); err != nil {
		t.Fatal(err)
	}
	if changes <= beforeChanges {
		t.Fatal("deferred progress did not publish change notification")
	}
	live, err := session.Snapshot(ctx, address, durable.CurrentDocumentPoint)
	if err != nil || live == nil || live.Value["output"] != "partial" {
		t.Fatalf("live snapshot = %+v, %v", live, err)
	}
	onDisk, err := store.Document(ctx, live.Record.ID, durable.CurrentDocumentPoint)
	if err != nil || onDisk == nil || onDisk.Value["output"] != "" || !slices.Equal(receipts, []durable.Seq{2}) {
		t.Fatalf("stored document = %+v, %v; receipts = %v", onDisk, err, receipts)
	}
	if err := session.Commit(ctx, func(tx durable.Tx) error {
		value, err := durable.TxDoc(tx, doc, root)
		if err != nil {
			return err
		}
		_, err = tx.AppendEntry(root, durable.EntryDraft{Kind: "note", Data: value.Get("output")})
		return err
	}, durable.CommitOptions{}); err != nil {
		t.Fatal(err)
	}
	onDisk, err = store.Document(ctx, live.Record.ID, durable.CurrentDocumentPoint)
	if err != nil || onDisk == nil || onDisk.Value["output"] != "partial" || !slices.Equal(receipts, []durable.Seq{2, 3, 4}) {
		t.Fatalf("stored document = %+v, %v; receipts = %v", onDisk, err, receipts)
	}
}

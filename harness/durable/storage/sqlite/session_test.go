package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/delta"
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
	if err != nil || onDisk == nil || onDisk.Value["output"] != "partial" || !slices.Equal(receipts, []durable.Seq{2, 3}) {
		t.Fatalf("stored document = %+v, %v; receipts = %v", onDisk, err, receipts)
	}
}

type countingStore struct {
	durable.Storage
	commits   atomic.Int64
	docReads  atomic.Int64
	findReads atomic.Int64
}

func (s *countingStore) Commit(ctx context.Context, batches [][]durable.StorageWrite, receive func(int, durable.Seq)) (durable.CommitResult, error) {
	s.commits.Add(1)
	return s.Storage.Commit(ctx, batches, receive)
}

func (s *countingStore) Document(ctx context.Context, id durable.DocumentID, at durable.DocumentPoint) (*durable.StoredDocument, error) {
	s.docReads.Add(1)
	return s.Storage.Document(ctx, id, at)
}

func (s *countingStore) FindDocument(ctx context.Context, address durable.DocumentAddress, at durable.DocumentPoint) (*durable.DocumentRecord, error) {
	s.findReads.Add(1)
	return s.Storage.FindDocument(ctx, address, at)
}

func TestUserDeferredCommitsCoalesceAndReadOnlyCommitDoesNotFlush(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	raw, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	store := &countingStore{Storage: raw}
	if _, err := store.Commit(ctx, [][]durable.StorageWrite{{
		durable.ConversationWrite{Value: durable.ConversationRecord{ID: durable.RootConversationID}},
	}}, nil); err != nil {
		t.Fatal(err)
	}
	var flushFn func()
	session, err := durable.OpenSession(ctx, store, durable.SessionOptions{
		SetTimer: func(_ time.Duration, fn func()) func() {
			flushFn = fn
			return func() {}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close(ctx)

	doc := durable.DefineDoc(durable.DocDefinition[durable.JSONObject]{
		Kind: "progress", Version: 1,
		History: durable.HistoryLatest, Fork: durable.ForkInitial,
		Initial: func() durable.JSONObject { return durable.JSONObject{"text": ""} },
	})
	address := durable.DocumentAddress{Kind: "progress", Scope: durable.DocumentRecordScope{Kind: durable.ScopeConversation, ConversationID: durable.RootConversationID}}
	if err := session.Commit(ctx, func(tx durable.Tx) error {
		_, err := durable.TxDoc(tx, doc, durable.RootConversationID)
		return err
	}, durable.CommitOptions{}); err != nil {
		t.Fatal(err)
	}
	commitsAfterCreate := store.commits.Load()
	var text string
	for range 50 {
		text += "x"
		if err := session.Commit(ctx, func(tx durable.Tx) error {
			d, err := durable.TxDoc(tx, doc, durable.RootConversationID)
			if err != nil {
				return err
			}
			return d.Assign("text", text, delta.Plan{})
		}, durable.CommitOptions{Persistence: durable.PersistDeferred}); err != nil {
			t.Fatal(err)
		}
	}
	if got := store.commits.Load(); got != commitsAfterCreate {
		t.Fatalf("deferred commits flushed early: got %d commits, want %d", got, commitsAfterCreate)
	}
	// A read-only Commit opening a document must not flush pending deferred writes.
	if err := session.Commit(ctx, func(tx durable.Tx) error {
		_, err := durable.TxDoc(tx, doc, durable.RootConversationID)
		return err
	}, durable.CommitOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := store.commits.Load(); got != commitsAfterCreate {
		t.Fatalf("read-only Commit flushed deferred writes: got %d commits, want %d", got, commitsAfterCreate)
	}
	if err := session.Commit(ctx, func(tx durable.Tx) error {
		_, err := tx.AppendEntry(durable.RootConversationID, durable.EntryDraft{Kind: "note", Data: "unrelated"})
		return err
	}, durable.CommitOptions{}); err != nil {
		t.Fatal(err)
	}
	commitsAfterCreate++
	before, err := raw.FindDocument(ctx, address, durable.CurrentDocumentPoint)
	if err != nil || before == nil {
		t.Fatal(err)
	}
	disk, err := raw.Document(ctx, before.ID, durable.CurrentDocumentPoint)
	if err != nil || disk == nil || disk.Value["text"] != "" {
		t.Fatalf("unrelated write flushed progress: %+v %v", disk, err)
	}
	if flushFn == nil {
		t.Fatal("deferred commit did not arm flush timer")
	}
	flushFn()
	if got := store.commits.Load() - commitsAfterCreate; got != 1 {
		t.Fatalf("50 deferred commits triggered %d storage commits, want 1", got)
	}
	readsBefore := store.docReads.Load()
	snap, err := session.Snapshot(ctx, address, durable.CurrentDocumentPoint)
	if err != nil || snap == nil || snap.Value["text"] != text {
		t.Fatalf("snapshot after flush = %+v, %v", snap, err)
	}
	if got := store.docReads.Load() - readsBefore; got != 0 {
		t.Fatalf("snapshot after flush hit storage %d times, want 0 (cache hit)", got)
	}
	onDisk, err := raw.Document(ctx, snap.Record.ID, durable.CurrentDocumentPoint)
	if err != nil || onDisk == nil || onDisk.Value["text"] != text {
		t.Fatalf("on-disk document after flush = %+v, %v", onDisk, err)
	}
	if err := session.Close(ctx); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var ops int
	if err := db.QueryRowContext(ctx, "SELECT json_array_length(content) FROM exec_document_revisions WHERE document_id = ? AND kind = 'delta' ORDER BY seq DESC LIMIT 1", snap.Record.ID).Scan(&ops); err != nil || ops != 1 {
		t.Fatalf("flushed %d ops, want one: %v", ops, err)
	}
	reopened, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close(ctx)
	restored, err := reopened.Document(ctx, snap.Record.ID, durable.CurrentDocumentPoint)
	if err != nil || restored == nil || restored.Value["text"] != text {
		t.Fatalf("reopened progress = %v, %v", restored, err)
	}
}

func TestUserSessionKeepsActiveAndPendingDocuments(t *testing.T) {
	t.Parallel()
	synctest.Test(t, checkDocumentRetention)
}

func checkDocumentRetention(t *testing.T) {
	ctx := t.Context()
	raw, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "state.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	store := &countingStore{Storage: raw}
	if _, err := store.Commit(ctx, [][]durable.StorageWrite{{
		durable.ConversationWrite{Value: durable.ConversationRecord{ID: durable.RootConversationID}},
	}}, nil); err != nil {
		t.Fatal(err)
	}
	session, err := durable.OpenSession(ctx, store, durable.SessionOptions{
		SetTimer: func(time.Duration, func()) func() { return func() {} },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close(ctx)

	heldDoc := durable.DefineDoc(durable.DocDefinition[durable.JSONObject]{
		Kind: "held", Version: 1,
		History: durable.HistoryLatest, Fork: durable.ForkInitial,
		Initial: func() durable.JSONObject { return durable.JSONObject{"v": float64(0)} },
	})
	if err := session.Commit(ctx, func(tx durable.Tx) error {
		_, err := durable.TxDoc(tx, heldDoc, durable.RootConversationID)
		return err
	}, durable.CommitOptions{}); err != nil {
		t.Fatal(err)
	}
	// Active documents remain cached even beyond the former count limit.
	for i := range 270 {
		other := durable.DefineDoc(durable.DocDefinition[durable.JSONObject]{
			Kind: fmt.Sprintf("other.%d", i), Version: 1,
			History: durable.HistoryLatest, Fork: durable.ForkInitial,
			Initial: func() durable.JSONObject { return durable.JSONObject{"i": float64(i)} },
		})
		if err := session.Commit(ctx, func(tx durable.Tx) error {
			_, err := durable.TxDoc(tx, other, durable.RootConversationID)
			return err
		}, durable.CommitOptions{}); err != nil {
			t.Fatal(err)
		}
	}

	// Stage an uncommitted deferred update on heldDoc.
	if err := session.Commit(ctx, func(tx durable.Tx) error {
		d, err := durable.TxDoc(tx, heldDoc, durable.RootConversationID)
		if err != nil {
			return err
		}
		return d.Set("v", float64(99))
	}, durable.CommitOptions{Persistence: durable.PersistDeferred}); err != nil {
		t.Fatal(err)
	}

	reads := store.docReads.Load()
	for i := range 270 {
		addr := durable.DocumentAddress{
			Kind:  fmt.Sprintf("other.%d", i),
			Scope: durable.DocumentRecordScope{Kind: durable.ScopeConversation, ConversationID: durable.RootConversationID},
		}
		if _, err := session.Snapshot(ctx, addr, durable.CurrentDocumentPoint); err != nil {
			t.Fatal(err)
		}
	}

	if store.docReads.Load() != reads {
		t.Fatal("recently used documents were reloaded")
	}
	// Advance the virtual clock beyond idle expiry with the store timer disabled.
	<-time.After(11 * time.Minute)
	synctest.Wait()
	cold := durable.DocumentAddress{Kind: "other.0", Scope: durable.DocumentRecordScope{Kind: durable.ScopeConversation, ConversationID: durable.RootConversationID}}
	if d, err := session.Snapshot(ctx, cold, durable.CurrentDocumentPoint); err != nil || d == nil || d.Value["i"] != float64(0) || store.docReads.Load() != reads+1 {
		t.Fatalf("idle document reload: %+v, %v", d, err)
	}

	readsBefore := store.docReads.Load()
	heldAddr := durable.DocumentAddress{Kind: "held", Scope: durable.DocumentRecordScope{Kind: durable.ScopeConversation, ConversationID: durable.RootConversationID}}
	snap, err := session.Snapshot(ctx, heldAddr, durable.CurrentDocumentPoint)
	if err != nil || snap == nil || snap.Value["v"] != float64(99) {
		t.Fatalf("held snapshot = %+v, %v; want v=99", snap, err)
	}
	if got := store.docReads.Load() - readsBefore; got != 0 {
		t.Fatalf("held deferred doc was evicted (docReads=%d)", got)
	}

}

func TestUserReadDocumentReplays200Deltas(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "state.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(ctx)

	record := durable.DocumentRecord{
		ID: 2, Kind: "live", History: durable.HistoryLatest, Fork: durable.ForkInitial,
		Scope: durable.DocumentRecordScope{Kind: durable.ScopeConversation, ConversationID: 1},
	}
	batches := make([][]durable.StorageWrite, 0, 201)
	batches = append(batches, []durable.StorageWrite{
		durable.DocumentCreateWrite{
			Record:  record,
			Content: durable.DocumentContent{Kind: durable.ContentBase, Version: 1, Value: durable.JSONObject{"n": float64(0), "items": []any{}}},
		},
	})
	for i := 1; i <= 200; i++ {
		batches = append(batches, []durable.StorageWrite{
			durable.DocumentChangeWrite{
				ID: record.ID,
				Content: durable.DocumentContent{
					Kind:    durable.ContentDelta,
					Version: 1,
					Ops: []durable.Op{
						{"s", []any{"n"}, float64(i)},
						{"s", []any{"payload"}, fmt.Sprintf("value-%d", i)},
					},
				},
			},
		})
	}
	if _, err := store.Commit(ctx, batches, nil); err != nil {
		t.Fatal(err)
	}
	got, err := store.Document(ctx, record.ID, durable.CurrentDocumentPoint)
	if err != nil || got == nil {
		t.Fatalf("Document = %+v, %v", got, err)
	}
	if got.DeltasSinceBase != 200 || got.Value["n"] != float64(200) || got.Value["payload"] != "value-200" {
		t.Fatalf("replayed doc = deltas:%d n:%v payload:%v", got.DeltasSinceBase, got.Value["n"], got.Value["payload"])
	}
}

func TestUserDeferredReplayPreservesSplicesAndOverflow(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "state.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	root := durable.RootConversationID
	if _, err := store.Commit(ctx, [][]durable.StorageWrite{{durable.ConversationWrite{Value: durable.ConversationRecord{ID: root}}}}, nil); err != nil {
		t.Fatal(err)
	}
	var flush func()
	session, err := durable.OpenSession(ctx, store, durable.SessionOptions{SetTimer: func(_ time.Duration, f func()) func() { flush = f; return func() {} }})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close(ctx)
	doc := durable.DefineDoc(durable.DocDefinition[durable.JSONObject]{Kind: "progress", Version: 1, History: durable.HistoryLatest, Fork: durable.ForkInitial, Initial: func() durable.JSONObject { return durable.JSONObject{"items": []any{durable.JSONObject{}}} }})
	update := func(change func(*delta.Object) error) {
		t.Helper()
		if err := session.Commit(ctx, func(tx durable.Tx) error {
			d, err := durable.TxDoc(tx, doc, root)
			if err != nil {
				return err
			}
			return change(d)
		}, durable.CommitOptions{Persistence: durable.PersistDeferred}); err != nil {
			t.Fatal(err)
		}
	}
	update(func(d *delta.Object) error { return d.Set("ready", true) })
	update(func(d *delta.Object) error { return d.Array("items").Object(0).Set("v", "first") })
	update(func(d *delta.Object) error {
		a := d.Array("items")
		if _, err := a.Splice(0, 0, durable.JSONObject{}); err != nil {
			return err
		}
		return a.Object(0).Set("v", "second")
	})
	flush()
	addr := durable.DocumentAddress{Kind: "progress", Scope: durable.DocumentRecordScope{Kind: durable.ScopeConversation, ConversationID: root}}
	stored, err := session.Snapshot(ctx, addr, durable.CurrentDocumentPoint)
	if err != nil || stored == nil {
		t.Fatalf("snapshot: %v, %v", stored, err)
	}
	disk, err := store.Document(ctx, stored.Record.ID, durable.CurrentDocumentPoint)
	if err != nil || disk == nil || disk.DeltasSinceBase != 1 || !reflect.DeepEqual(stored.Value, disk.Value) {
		t.Fatalf("splice replay: %+v %v", disk, err)
	}
	update(func(d *delta.Object) error {
		for i := range 10_000 {
			if err := d.Set(fmt.Sprint(i), true); err != nil {
				return err
			}
		}
		return nil
	})
	update(func(d *delta.Object) error { return d.Set("last", "ok") })
	flush()
	disk, err = store.Document(ctx, stored.Record.ID, durable.CurrentDocumentPoint)
	if err != nil || disk == nil || disk.DeltasSinceBase != 0 || disk.Value["last"] != "ok" || len(disk.Value) != 10003 {
		t.Fatalf("missing overflow checkpoint: %v", err)
	}
}

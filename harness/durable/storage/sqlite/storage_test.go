package sqlite_test

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

func TestUserStoredPrefixSurvivesRefusedBatch(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	ctx := t.Context()
	store, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(ctx)

	// A refused batch must roll back even when part of that batch was valid.
	conversation := durable.ConversationRecord{ID: 1}
	makeEntry := func(id durable.EntryID) durable.EntryWrite {
		return durable.EntryWrite{Value: durable.EntryRecord{ID: id, ConversationID: 1, Kind: "note"}}
	}
	var received []durable.Seq
	result, err := store.Commit(ctx, [][]durable.StorageWrite{
		{durable.ConversationWrite{Value: conversation}, makeEntry(2)},
		{makeEntry(3), makeEntry(2)},
		{makeEntry(4)},
	}, func(index int, seq durable.Seq) {
		if index != len(received) {
			t.Errorf("receipt index = %d, want %d", index, len(received))
		}
		received = append(received, seq)
		entry, err := store.Entry(ctx, 2)
		if err != nil || entry == nil || entry.CommitSeq != seq {
			t.Errorf("receipt published before its entry is durable: %+v, %v", entry, err)
		}
	})
	if err != nil || result.Kind != durable.CommitRefused || result.Stored != 1 || result.Refused == nil ||
		!slices.Equal(received, []durable.Seq{1}) {
		t.Fatalf("commit = %+v, %v; receipts = %v", result, err, received)
	}
	if err := store.Close(ctx); err != nil {
		t.Fatal(err)
	}

	reopened, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close(ctx)
	entries, err := reopened.ScanEntries(ctx, durable.EntryQuery{ConversationID: 1}, 10, nil)
	if err != nil || len(entries.Items) != 1 || entries.Items[0].ID != 2 {
		t.Fatalf("reopened entries = %+v, %v", entries, err)
	}
}

func TestUserOldStateHistoryReadsFromCopy(t *testing.T) {
	t.Parallel()
	fixture := os.Getenv("DEX_LEGACY_ENGINE_FIXTURE")
	if fixture == "" {
		t.Skip("set DEX_LEGACY_ENGINE_FIXTURE to the T-211 legacy database")
	}
	data, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "state.sqlite")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	store, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(ctx)

	type row struct {
		id   durable.EntryID
		role string
		text string
	}
	query := durable.EntryQuery{ConversationID: 2, Order: new(durable.ScanAscending)}
	var actual []row
	var ids []durable.EntryID
	var cursor durable.Cursor
	for {
		page, err := store.ScanEntries(ctx, query, 2, cursor)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range page.Items {
			ids = append(ids, entry.ID)
			for _, message := range entry.Model {
				switch m := message.(type) {
				case ai.UserMessage:
					actual = append(actual, row{entry.ID, "user", string(m.Content.(ai.UserText))})
				case ai.AssistantMessage:
					actual = append(actual, row{entry.ID, "assistant", ai.ContentText(m.Content)})
				}
			}
		}
		if page.Next == nil {
			break
		}
		cursor = *page.Next
	}
	want := []row{
		{8, "user", "fixture first message"},
		{12, "assistant", "echo: fixture first message"},
		{13, "user", "fixture second message"},
		{16, "assistant", "echo: fixture second message"},
	}
	if !slices.Equal(actual, want) || !slices.Equal(ids, []durable.EntryID{8, 11, 12, 13, 16}) {
		t.Fatalf("old history = %+v, IDs = %v", actual, ids)
	}
	for i, request := range []string{"legacy-request-1", "legacy-request-2"} {
		before, err := store.SubmissionByRequest(ctx, 2, request)
		if err != nil {
			t.Fatal(err)
		}
		if before == nil || before.ID != []durable.SubmissionID{9, 14}[i] || before.Status != durable.SubmissionDone ||
			before.Answer == nil || *before.Answer != []durable.EntryID{12, 16}[i] {
			t.Fatalf("stored receipt for %s = %+v", request, before)
		}
		again, err := store.SubmissionByRequest(ctx, 2, request)
		if err != nil || !reflect.DeepEqual(before, again) {
			t.Fatalf("repeated stored receipt for %s = %+v, %v", request, again, err)
		}
	}
}

func TestUserRewindableDocumentChangesAndCopies(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "state.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(ctx)
	source := durable.DocumentRecord{
		ID: 2, Kind: "notes", History: durable.HistoryRewindable, Fork: durable.ForkAsOf,
		Scope: durable.DocumentRecordScope{Kind: durable.ScopeConversation, ConversationID: 1},
	}
	dest := source
	dest.ID, dest.Scope.ConversationID = 3, 4
	result, err := store.Commit(ctx, [][]durable.StorageWrite{
		{durable.DocumentCreateWrite{Record: source, Content: durable.DocumentContent{
			Kind: durable.ContentBase, Version: 1, Value: durable.JSONObject{"note": "draft"},
		}}},
		{durable.DocumentChangeWrite{ID: source.ID, Content: durable.DocumentContent{
			Kind: durable.ContentDelta, Version: 1, Ops: []durable.Op{{"s", []any{"note"}, "final"}},
		}}},
		{durable.DocumentCopyWrite{Record: dest, Source: durable.DocumentCopySource{ID: source.ID, At: durable.DocumentPoint{Seq: 1}}}},
	}, nil)
	if err != nil || result.Stored != 3 || result.Kind != durable.CommitStored {
		t.Fatalf("commit = %+v, %v", result, err)
	}
	for _, want := range []struct {
		id   durable.DocumentID
		at   durable.DocumentPoint
		note string
	}{
		{source.ID, durable.CurrentDocumentPoint, "final"},
		{source.ID, durable.DocumentPoint{Seq: 1}, "draft"},
		{dest.ID, durable.CurrentDocumentPoint, "draft"},
	} {
		got, err := store.Document(ctx, want.id, want.at)
		if err != nil || got == nil || got.Value["note"] != want.note {
			t.Fatalf("document %d at %+v = %+v, %v; want note %q", want.id, want.at, got, err, want.note)
		}
	}
}

func TestUserDatabaseFailureDoesNotPublishEarlierWrites(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	ctx := t.Context()
	store, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(ctx)

	var receipts []durable.Seq
	result, err := store.Commit(ctx, [][]durable.StorageWrite{
		{durable.ConversationWrite{Value: durable.ConversationRecord{ID: 1}}},
		{durable.TaskWrite{Value: durable.RawTask{
			ID: 2, ConversationID: 1, Kind: "invalid",
			State: durable.TaskState[durable.JSONValue, durable.JSONValue]{Status: "violates SQLite constraint"},
		}}},
	}, func(_ int, seq durable.Seq) { receipts = append(receipts, seq) })
	if err == nil || result.Stored != 0 || len(receipts) != 0 {
		t.Fatalf("commit = %+v, %v; receipts = %v", result, err, receipts)
	}
	if err := store.Close(ctx); err != nil {
		t.Fatal(err)
	}
	reopened, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close(ctx)
	got, err := reopened.Conversation(ctx, 1)
	if err != nil || got != nil {
		t.Fatalf("reopened conversation = %+v, %v; want rolled-back write", got, err)
	}
}

func TestUserReadsCommittedEntriesConcurrentlyWithWrites(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	ctx := t.Context()
	store, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(ctx)

	if _, err := store.Commit(ctx, [][]durable.StorageWrite{
		{durable.ConversationWrite{Value: durable.ConversationRecord{ID: 1}}},
	}, nil); err != nil {
		t.Fatal(err)
	}

	const total = 40
	errCh := make(chan error, 4)
	done := make(chan struct{})
	for range 3 {
		go func() {
			for {
				select {
				case <-done:
					errCh <- nil
					return
				default:
					if _, err := store.ScanEntries(ctx, durable.EntryQuery{ConversationID: 1}, 16, nil); err != nil {
						errCh <- err
						return
					}
				}
			}
		}()
	}

	for i := 1; i <= total; i++ {
		id := durable.EntryID(i + 1)
		result, err := store.Commit(ctx, [][]durable.StorageWrite{
			{durable.EntryWrite{Value: durable.EntryRecord{ID: id, ConversationID: 1, Kind: "note"}}},
		}, nil)
		if err != nil || result.Kind != durable.CommitStored {
			close(done)
			t.Fatalf("commit %d = %+v, %v", id, result, err)
		}
		got, err := store.Entry(ctx, id)
		if err != nil || got == nil || got.Entry.ID != id {
			close(done)
			t.Fatalf("read after commit %d = %+v, %v", id, got, err)
		}
	}
	close(done)
	for range 3 {
		if err := <-errCh; err != nil {
			t.Fatalf("concurrent reader error: %v", err)
		}
	}
	if err := store.Close(ctx); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestUserStorageMigrationKeepsCallerTrigger(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	v4, err := sqlite.OpenUpTo(ctx, path, sqlite.Options{}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if err := v4.Close(ctx); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	var version, columns, indexes int
	if err := raw.QueryRowContext(ctx, `SELECT version FROM durable_schema WHERE singleton=1`).Scan(&version); err != nil || version != 4 {
		t.Fatalf("OpenUpTo(4) schema version = %d, want 4 (%v)", version, err)
	}
	if err := raw.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('exec_record_ids') WHERE name='bot_id'`).Scan(&columns); err != nil || columns != 1 {
		t.Fatalf("OpenUpTo(4) bot_id column count = %d, want 1 (%v)", columns, err)
	}
	if err := raw.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE name='exec_record_ids_bot' AND type='index'`).Scan(&indexes); err != nil || indexes != 1 {
		t.Fatalf("OpenUpTo(4) exec_record_ids_bot index count = %d, want 1 (%v)", indexes, err)
	}
	if _, err := raw.ExecContext(ctx, `CREATE TABLE caller_bots(id TEXT PRIMARY KEY) STRICT`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `CREATE TRIGGER delete_bot_execution AFTER DELETE ON caller_bots BEGIN SELECT 1; END`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close(ctx)
	raw, err = sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var colsAfter, idxAfter, trgAfter int
	if err := raw.QueryRowContext(ctx, `SELECT version FROM durable_schema WHERE singleton=1`).Scan(&version); err != nil || version != 5 {
		t.Fatalf("schema version = %d, %v", version, err)
	}
	if err := raw.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('exec_record_ids') WHERE name='bot_id'`).Scan(&colsAfter); err != nil || colsAfter != 0 {
		t.Fatalf("legacy bot_id columns = %d, %v", colsAfter, err)
	}
	if err := raw.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE name='exec_record_ids_bot' AND type='index'`).Scan(&idxAfter); err != nil || idxAfter != 0 {
		t.Fatalf("legacy index count = %d, %v", idxAfter, err)
	}
	if err := raw.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE name='delete_bot_execution' AND type='trigger'`).Scan(&trgAfter); err != nil || trgAfter != 1 {
		t.Fatalf("caller trigger count = %d, %v", trgAfter, err)
	}
}

func TestUserOpenUpToStopsAtEachTarget(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	for _, target := range []int{1, 2, 3, 4, 5} {
		t.Run(fmt.Sprintf("v%d", target), func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "state.sqlite")
			store, err := sqlite.OpenUpTo(ctx, path, sqlite.Options{}, target)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Close(ctx); err != nil {
				t.Fatal(err)
			}
			store, err = sqlite.OpenUpTo(ctx, path, sqlite.Options{}, target)
			if err != nil {
				t.Fatalf("reopen target %d: %v", target, err)
			}
			defer store.Close(ctx)
			raw, err := sql.Open("sqlite", "file:"+path)
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			var version int
			if err := raw.QueryRowContext(ctx, `SELECT version FROM durable_schema WHERE singleton=1`).Scan(&version); err != nil || version != target {
				t.Fatalf("version = %d, want %d (%v)", version, target, err)
			}
			if target < 4 {
				assertTableCount := func(name string, want int) {
					var n int
					if err := raw.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table' AND name=?`, name).Scan(&n); err != nil || n != want {
						t.Fatalf("table %s count = %d, want %d (%v)", name, n, want, err)
					}
				}
				assertTableCount("conversations", 1)
				assertTableCount("exec_conversations", 0)
			} else {
				var n int
				if err := raw.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='exec_conversations'`).Scan(&n); err != nil || n != 1 {
					t.Fatalf("exec_conversations table count = %d, want 1 (%v)", n, err)
				}
			}
		})
	}
}

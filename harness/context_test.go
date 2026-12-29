package harness

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

func TestUserHistoryReplaysResultsInCallOrderAfterReopen(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	ctx := t.Context()
	store, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(ctx)
	conversation := durable.RootConversationID
	assistant := ai.AssistantMessage{Content: []ai.AssistantContentBlock{
		ai.ToolCall{ID: "first", Name: "read", Arguments: ai.JSONObject{"path": "one"}},
		ai.ToolCall{ID: "second", Name: "read", Arguments: ai.JSONObject{"path": "two"}},
	}}
	if result, err := store.Commit(ctx, [][]durable.StorageWrite{
		{
			durable.ConversationWrite{Value: durable.ConversationRecord{ID: conversation}},
			durable.EntryWrite{Value: durable.EntryRecord{
				ID: 2, ConversationID: conversation, Kind: "pi.assistant", Model: []ai.Message{assistant},
			}},
		},
		{durable.EntryWrite{Value: durable.EntryRecord{
			ID: 3, ConversationID: conversation, Kind: "pi.tool-result",
			Model: []ai.Message{ai.ToolResultMessage{ToolCallID: "second", ToolName: "read"}},
		}}},
		{durable.EntryWrite{Value: durable.EntryRecord{
			ID: 4, ConversationID: conversation, Kind: "pi.tool-result",
			Model: []ai.Message{ai.ToolResultMessage{ToolCallID: "first", ToolName: "read"}},
		}}},
	}, nil); err != nil || result.Kind != durable.CommitStored {
		t.Fatalf("commit = %+v, %v", result, err)
	}
	if err := store.Close(ctx); err != nil {
		t.Fatal(err)
	}
	reopened, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close(ctx)
	rows, err := reopened.ScanEntries(ctx, durable.EntryQuery{ConversationID: conversation, Order: new(durable.ScanAscending)}, 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	var messages []ai.Message
	for _, row := range rows.Items {
		messages = append(messages, row.Model...)
	}
	var got []string
	for _, message := range OrderToolResults(messages) {
		if result, ok := message.(ai.ToolResultMessage); ok {
			got = append(got, result.ToolCallID)
		}
	}
	if want := []string{"first", "second"}; !slices.Equal(got, want) {
		t.Fatalf("replayed results = %v, want %v", got, want)
	}
}

// Pause between real SQLite pages without holding a connection.
type pausedHistory struct {
	durable.Storage
	paused, resume chan struct{}
}

func (s *pausedHistory) ScanEntries(ctx context.Context, q durable.EntryQuery, limit int, cursor durable.Cursor) (durable.Page[durable.EntryRecord, durable.Cursor], error) {
	page, err := s.Storage.ScanEntries(ctx, q, limit, cursor)
	if err == nil && q.OmitData && page.Next != nil && q.Order != nil && *q.Order == durable.ScanAscending && cursor == nil {
		close(s.paused)
		select {
		case <-s.resume:
		case <-ctx.Done():
			return page, ctx.Err()
		}
	}
	return page, err
}

func TestUserGenerationKeepsForkAndEditsAcrossConcurrentReset(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "history.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	store := &pausedHistory{Storage: db, paused: make(chan struct{}), resume: make(chan struct{})}
	h, err := OpenHarness(ctx, store, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(context.WithoutCancel(ctx))
	parent, err := h.CreateConversation(ctx, ConversationCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// An edit on the child supplies the first message of an otherwise empty entry.
	var target, at durable.EntryID
	_, err = parent.Commit(ctx, func(tx durable.Tx) (any, error) {
		for i := range 260 {
			entry, err := tx.AppendEntry(parent.ID(), durable.EntryDraft{Kind: "note", Data: "preserved", HeadSelf: i == 0})
			if err != nil {
				return nil, err
			}
			if i == 1 {
				target = entry.ID
			}
			at = entry.ID
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	child, err := parent.Fork(ctx, at, ConversationCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	appendEntry := func(c Conversation, draft durable.EntryDraft) {
		t.Helper()
		if _, err := c.Commit(ctx, func(tx durable.Tx) (any, error) { return tx.AppendEntry(c.ID(), draft) }); err != nil {
			t.Fatal(err)
		}
	}
	msg := func(text string) []ai.Message { return []ai.Message{ai.UserMessage{Content: ai.UserText(text)}} }
	appendEntry(parent, durable.EntryDraft{Kind: "pi.user", Model: msg("outside fork")})
	appendEntry(child, durable.EntryDraft{Kind: "edit", Edits: []durable.ContextEdit{{Target: target, Action: durable.ContextReplace, Messages: msg("before")}, {Target: target, Action: durable.ContextReplace, Messages: msg("edited")}}})
	view, err := child.Context(ctx, nil)
	if err != nil || len(view.Entries) != 261 || view.Entries[1].Data != "preserved" || len(view.Contributions[1]) != 1 {
		t.Fatalf("public context: %d entries, %v", len(view.Entries), err)
	}
	// A reset must commit while generation is reading, without entering its pinned revision.
	done := make(chan error, 1)
	go func() {
		got, err := child.(*conversation).generationContext(ctx)
		if err == nil && !reflect.DeepEqual(got.Messages, msg("edited")) {
			err = fmt.Errorf("generation messages = %+v", got.Messages)
		}
		done <- err
	}()
	select {
	case <-store.paused:
	case err := <-done:
		t.Fatalf("generation ended before pagination: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	appendEntry(child, durable.EntryDraft{Kind: "pi.reset", HeadSelf: true, Model: msg("later")})
	close(store.resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	checkHistory(t, child)

	// Closing between pages must not return a partial prompt to the caller.
	store.paused, store.resume = make(chan struct{}), make(chan struct{})
	go func() {
		_, err := parent.(*conversation).generationContext(ctx)
		done <- err
	}()
	select {
	case <-store.paused:
	case err := <-done:
		t.Fatalf("parent ended before pagination: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	err = h.Close(ctx)
	close(store.resume)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("read continued through close")
	}
}

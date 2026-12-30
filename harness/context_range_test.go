package harness

import (
	"context"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

type countedHistory struct {
	durable.Storage
	rows  atomic.Int64
	pause atomic.Pointer[pausedHistory]
}

func (s *countedHistory) ScanEntries(ctx context.Context, q durable.EntryQuery, limit int, cursor durable.Cursor) (durable.Page[durable.EntryRecord, durable.Cursor], error) {
	store := s.Storage
	if q.OmitData && q.Order != nil && *q.Order == durable.ScanAscending {
		if paused := s.pause.Swap(nil); paused != nil {
			store = paused
		}
	}
	page, err := store.ScanEntries(ctx, q, limit, cursor)
	if q.OmitData && q.Order != nil && *q.Order == durable.ScanAscending {
		s.rows.Add(int64(len(page.Items)))
	}
	return page, err
}

func openHistory(t *testing.T, path string, opts Options) (Harness, *countedHistory) {
	t.Helper()
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	s := &countedHistory{Storage: db}
	h, err := OpenHarness(t.Context(), s, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := h.Close(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	return h, s
}

func addHistory(t *testing.T, c Conversation, d durable.EntryDraft) durable.EntryID {
	t.Helper()
	result, err := c.Commit(t.Context(), func(tx durable.Tx) (any, error) { return tx.AppendEntry(c.ID(), d) })
	if err != nil {
		t.Fatal(err)
	}
	return result.(durable.EntryRecord).ID
}

func checkHistory(t *testing.T, c Conversation) durable.ContextView {
	t.Helper()
	want, err := c.Context(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if want.Head != nil {
		want.Head.Data = nil
	}
	for i := range want.Entries {
		want.Entries[i].Data = nil
	}
	got, err := c.(*conversation).generationContext(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("generation = %+v, full = %+v", got, want)
	}
	return got
}

func TestUserGenerationReusesCommittedHistory(t *testing.T) {
	t.Parallel()
	h, s := openHistory(t, filepath.Join(t.TempDir(), "history.sqlite"), Options{})
	c, err := h.CreateConversation(t.Context(), ConversationCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	id := addHistory(t, c, durable.EntryDraft{Kind: "pi.user", Model: []ai.Message{ai.UserMessage{Content: ai.UserText("hello")}}})
	checkHistory(t, c)
	s.rows.Store(0)
	addHistory(t, c, durable.EntryDraft{Kind: "edit", Edits: []durable.ContextEdit{{Target: id, Action: durable.ContextReplace, Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("edited")}}}}})
	checkHistory(t, c)
	if got := s.rows.Load(); got != 0 {
		t.Fatalf("rescanned %d committed rows", got)
	}
}

func TestUserGenerationPreservesMarkerEditsAndIsolatesMessages(t *testing.T) {
	t.Parallel()
	h, s := openHistory(t, filepath.Join(t.TempDir(), "history.sqlite"), Options{})
	c, err := h.CreateConversation(t.Context(), ConversationCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	addHistory(t, c, durable.EntryDraft{Kind: "note"})
	id := addHistory(t, c, durable.EntryDraft{Kind: "pi.user", Model: []ai.Message{ai.UserMessage{Content: ai.UserText("original")}}})
	addHistory(t, c, durable.EntryDraft{Kind: "pi.compaction", Head: &id, Data: "private", Edits: []durable.ContextEdit{{Target: id, Action: durable.ContextReplace, Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("edited")}}}}})
	checkHistory(t, c)
	s.rows.Store(0)
	addHistory(t, c, durable.EntryDraft{Kind: "pi.compaction", Head: &id, Data: "private"})
	addHistory(t, c, durable.EntryDraft{Kind: "pi.system", Model: []ai.Message{ai.SystemMessage{Content: "system", Sections: ai.OrderedSections{{Name: "key", Value: new("value")}}}}})
	value, err := c.Commit(t.Context(), func(tx durable.Tx) (any, error) {
		return tx.AppendEntry(c.ID(), durable.EntryDraft{Kind: "pi.assistant", Data: "private", Model: []ai.Message{ai.AssistantMessage{Content: []ai.AssistantContentBlock{
			ai.ToolCall{ID: "first", Name: "read", Arguments: ai.JSONObject{"path": "one"}},
			ai.ToolCall{ID: "second", Name: "read", Arguments: ai.JSONObject{"path": "two"}},
		}}}})
	})
	if err != nil {
		t.Fatal(err)
	}
	mutate := func(m ai.Message) { m.(ai.AssistantMessage).Content[0].(ai.ToolCall).Arguments["path"] = "changed" }
	mutate(value.(durable.EntryRecord).Model[0])
	for _, call := range []string{"second", "first"} {
		addHistory(t, c, durable.EntryDraft{Kind: "pi.tool-result", Model: []ai.Message{ai.ToolResultMessage{ToolCallID: call, ToolName: "read"}}})
		checkHistory(t, c)
	}
	got := checkHistory(t, c)
	*got.Head.Head = 0
	*got.Messages[0].(ai.SystemMessage).Sections[0].Value = "changed"
	mutate(got.Messages[2])
	checkHistory(t, c)
	addHistory(t, c, durable.EntryDraft{Kind: "pi.reset", HeadSelf: true, Data: "private"})
	checkHistory(t, c)
	if n := s.rows.Load(); n != 0 {
		t.Fatalf("rescanned %d committed rows", n)
	}
}

func TestUserGenerationCatchesUpAfterConcurrentAppend(t *testing.T) {
	t.Parallel()
	for _, newer := range []bool{false, true} {
		name := "missed suffix"
		if newer {
			name = "newer read finishes first"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			h, s := openHistory(t, filepath.Join(t.TempDir(), "history.sqlite"), Options{})
			c, err := h.CreateConversation(ctx, ConversationCreateOptions{})
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.Commit(ctx, func(tx durable.Tx) (any, error) {
				for range 260 {
					if _, err := tx.AppendEntry(c.ID(), durable.EntryDraft{Kind: "note"}); err != nil {
						return nil, err
					}
				}
				return nil, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			pause := &pausedHistory{Storage: s.Storage, paused: make(chan struct{}), resume: make(chan struct{})}
			s.pause.Store(pause)
			done := make(chan error, 1)
			go func() {
				v, err := c.(*conversation).generationContext(ctx)
				if err == nil && len(v.Entries) != 260 {
					t.Errorf("pinned read returned %d entries", len(v.Entries))
				}
				done <- err
			}()
			select {
			case <-pause.paused:
			case err := <-done:
				t.Fatalf("ended before pagination: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			addHistory(t, c, durable.EntryDraft{Kind: "a"})
			want := int64(2)
			if newer {
				checkHistory(t, c)
				want = 0
			}
			close(pause.resume)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			addHistory(t, c, durable.EntryDraft{Kind: "b"})
			s.rows.Store(0)
			checkHistory(t, c)
			if n := s.rows.Load(); n != want {
				t.Fatalf("scanned %d rows, want %d", n, want)
			}
		})
	}
}

func TestUserGenerationRetainsHistoryAcrossTasks(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "history.sqlite")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	h, s := openHistory(t, path, Options{Models: makeParkModels(t, []aitest.ResponseStep{parkDoneMsg(), parkDoneMsg()})})
	change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}
	c, err := h.CreateConversation(ctx, ConversationCreateOptions{Agent: &change})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		s.rows.Store(0)
		if _, err := c.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("hello")}); err != nil {
			t.Fatal(err)
		}
		if err := c.WaitForIdle(ctx); err != nil {
			t.Fatal(err)
		}
		v := checkHistory(t, c)
		if len(v.Messages) < 2*(i+1) {
			t.Fatalf("missing turn %d: %+v", i, v.Messages)
		}
		if i == 1 && s.rows.Load() != 0 {
			t.Fatalf("second task read %d rows", s.rows.Load())
		}
	}
	if err := h.Close(ctx); err != nil {
		t.Fatal(err)
	}
	h2, s2 := openHistory(t, path, Options{})
	c2, err := h2.Conversation(ctx, c.ID())
	if err != nil {
		t.Fatal(err)
	}
	checkHistory(t, c2)
	if s2.rows.Load() == 0 {
		t.Fatal("reopened harness did not read history")
	}
}

func TestUserGenerationExpiresIdleHistory(t *testing.T) {
	t.Parallel()
	for _, zero := range []bool{false, true} {
		name := "default"
		if zero {
			name = "explicit zero"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var now atomic.Int64
			h, s := openHistory(t, filepath.Join(t.TempDir(), "history.sqlite"), Options{Now: func() float64 { return float64(now.Load()) }, Settings: func() *Settings { return &Settings{ContextRetentionSet: zero} }})
			c, err := h.CreateConversation(t.Context(), ConversationCreateOptions{})
			if err != nil {
				t.Fatal(err)
			}
			addHistory(t, c, durable.EntryDraft{Kind: "note"})
			checkHistory(t, c)
			s.rows.Store(0)
			now.Store(599999)
			checkHistory(t, c)
			if (s.rows.Load() > 0) != zero {
				t.Fatalf("read %d rows before default expiry", s.rows.Load())
			}
			now.Store(600000)
			s.rows.Store(0)
			checkHistory(t, c)
			if s.rows.Load() != 1 {
				t.Fatal("expired history was reused")
			}
		})
	}
}

func TestUserGenerationReleasesParkedHistory(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	reg := CreateRegistry()
	err := reg.Install(&durable.Extension{Name: "park", Tools: []*durable.ToolRegistration{{
		Name: "wait", Parameters: durable.JSONObject{"type": "object"},
		Execute: func(context.Context, any, durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
			return durable.ToolExecutionResult{Park: &durable.ToolPark{Kind: durable.ToolParkSleep, Signals: []durable.SignalKey{testDoneSignal.Key("done")}}}, nil
		},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	h, s := openHistory(t, filepath.Join(t.TempDir(), "history.sqlite"), Options{Registry: reg, Models: makeParkModels(t, []aitest.ResponseStep{parkToolCallMsg("wait")}), Settings: func() *Settings { return &Settings{ContextRetentionSet: true} }})
	change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}
	c, err := h.CreateConversation(ctx, ConversationCreateOptions{Agent: &change})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("go")}); err != nil {
		t.Fatal(err)
	}
	waitForSleepingTask(ctx, t, h, c.ID())
	s.rows.Store(0)
	for s.rows.Load() == 0 {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
		if _, err := c.(*conversation).generationContext(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUserGenerationIsolatesReasoningUsage(t *testing.T) {
	t.Parallel()
	h, s := openHistory(t, filepath.Join(t.TempDir(), "history.sqlite"), Options{})
	c, err := h.CreateConversation(t.Context(), ConversationCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	addHistory(t, c, durable.EntryDraft{Kind: "note"})
	checkHistory(t, c)
	s.rows.Store(0)
	value, err := c.Commit(t.Context(), func(tx durable.Tx) (any, error) {
		return tx.AppendEntry(c.ID(), durable.EntryDraft{Kind: "pi.assistant", Model: []ai.Message{ai.AssistantMessage{Usage: ai.Usage{Reasoning: new(7)}, Content: []ai.AssistantContentBlock{ai.TextContent{Text: "done"}}}}})
	})
	if err != nil {
		t.Fatal(err)
	}
	reasoning := value.(durable.EntryRecord).Model[0].(ai.AssistantMessage).Usage.Reasoning
	for _, source := range []string{"commit", "view"} {
		*reasoning = 99
		view, err := c.(*conversation).generationContext(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		reasoning = view.Messages[0].(ai.AssistantMessage).Usage.Reasoning
		if *reasoning != 7 {
			t.Errorf("%s mutation changed cached reasoning to %d", source, *reasoning)
		}
	}
	if n := s.rows.Load(); n != 0 {
		t.Fatalf("rescanned %d committed rows", n)
	}
}

type pausedContextStorage struct {
	durable.Storage
	paused, resume chan struct{}
	once           atomic.Bool
}

func (s *pausedContextStorage) ScanEntries(ctx context.Context, q durable.EntryQuery, limit int, cursor durable.Cursor) (durable.Page[durable.EntryRecord, durable.Cursor], error) {
	page, err := s.Storage.ScanEntries(ctx, q, limit, cursor)
	if err == nil && q.Order != nil && *q.Order == durable.ScanAscending && page.Next != nil && cursor == nil && s.once.CompareAndSwap(false, true) {
		close(s.paused)
		select {
		case <-s.resume:
		case <-ctx.Done():
			return page, ctx.Err()
		}
	}
	return page, err
}

func TestUserContextReleasesLockWhilePaging(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "context-lock.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	store := &pausedContextStorage{Storage: db, paused: make(chan struct{}), resume: make(chan struct{})}
	h, err := OpenHarness(ctx, store, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := h.Close(context.WithoutCancel(ctx)); err != nil {
			t.Error(err)
		}
	}()
	c, err := h.CreateConversation(ctx, ConversationCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	empty, err := c.Context(ctx, nil)
	if err != nil || len(empty.Entries) != 0 {
		t.Fatalf("empty context = %+v, %v", empty, err)
	}
	if _, err := c.Commit(ctx, func(tx durable.Tx) (any, error) {
		for range 260 {
			if _, err := tx.AppendEntry(c.ID(), durable.EntryDraft{Kind: "pi.user", Model: []ai.Message{ai.UserMessage{Content: ai.UserText("hi")}}}); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		v, err := c.Context(ctx, nil)
		if err == nil && len(v.Entries) != 260 {
			t.Errorf("pinned context returned %d entries, want 260", len(v.Entries))
		}
		done <- err
	}()
	select {
	case <-store.paused:
	case err := <-done:
		t.Fatalf("ended before pagination paused: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// Committing while Context is paused between pages must not block on the ReadView lock.
	committed := make(chan error, 1)
	go func() {
		_, err := c.Commit(ctx, func(tx durable.Tx) (any, error) {
			_, err := tx.AppendEntry(c.ID(), durable.EntryDraft{Kind: "pi.user", Model: []ai.Message{ai.UserMessage{Content: ai.UserText("after")}}})
			return nil, err
		})
		committed <- err
	}()
	select {
	case err := <-committed:
		if err != nil {
			close(store.resume)
			t.Fatalf("concurrent commit failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		close(store.resume)
		t.Fatal("conversation.Context held ReadView lock while paging entries")
	}
	close(store.resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// Context with explicit At still validates visibility and bounds.
	head, err := c.LatestHead(ctx, nil)
	if err != nil || head != nil {
		t.Fatalf("LatestHead = %+v, %v", head, err)
	}
}

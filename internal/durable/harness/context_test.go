package harness

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/vaayne/dex/internal/ai"
	"github.com/vaayne/dex/internal/durable"
	"github.com/vaayne/dex/internal/durable/storage/sqlite"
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

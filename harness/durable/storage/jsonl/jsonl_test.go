package jsonl_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/jsonl"
)

func TestJSONLRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	open := func(readOnly bool) *jsonl.Storage {
		s, err := jsonl.Open(ctx, dir, jsonl.Options{ReadOnly: readOnly, Sync: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := s.Close(context.WithoutCancel(ctx)); err != nil {
				t.Error(err)
			}
		})
		return s
	}
	s := open(false)
	conversation := durable.ConversationWrite{Value: durable.ConversationRecord{ID: 1}}
	task := durable.TaskWrite{Value: durable.RawTask{ID: 2, ConversationID: 1, Kind: "test.task", Version: 1, State: durable.TaskState[any, any]{Status: durable.TaskPending, Checkpoint: new(any(durable.JSONObject{"phase": "job"}))}}}
	doc := durable.DocumentCreateWrite{Record: durable.DocumentRecord{ID: 3, Scope: durable.DocumentRecordScope{Kind: durable.ScopeSession}, Kind: "note"}, Content: durable.DocumentContent{Kind: durable.ContentBase, Version: 1, Value: durable.JSONObject{"text": "saved"}}}
	var received []durable.Seq
	r, err := s.Commit(ctx, [][]durable.StorageWrite{{conversation, task}, {doc}, {conversation}}, func(_ int, n durable.Seq) { received = append(received, n) })
	if err != nil || r.Stored != 2 || r.Kind != durable.CommitRefused || len(received) != 2 || received[1] != 2 {
		t.Fatalf("commit %+v %v %v", r, received, err)
	}
	if err = s.Close(ctx); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "main.jsonl")
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, append(before, '{'), 0600); err != nil {
		t.Fatal(err)
	}
	viewer := open(true)
	if _, err = viewer.Commit(ctx, nil, nil); err == nil {
		t.Fatal("read-only commit")
	}
	if err = viewer.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(file); err != nil || len(data) != len(before)+1 {
		t.Fatalf("viewer changed log: %v", err)
	}
	writer := open(false)
	if data, err := os.ReadFile(file); err != nil || string(data) != string(before) {
		t.Fatalf("torn tail: %v", err)
	}
	if got, err := writer.Task(ctx, 2); err != nil || got == nil || got.Kind != "test.task" {
		t.Fatalf("task %+v: %v", got, err)
	}
	if got, err := writer.Document(ctx, 3, durable.CurrentDocumentPoint); err != nil || got == nil || got.Value["text"] != "saved" {
		t.Fatalf("doc %+v: %v", got, err)
	}
	doc.Content.Value["text"] = "new"
	task.Value.State = durable.TaskState[any, any]{Status: durable.TaskTerminal, Outcome: &durable.TaskOutcome[any]{Status: durable.OutcomeCompleted, Result: new(any("result"))}}
	if _, err := writer.Commit(ctx, [][]durable.StorageWrite{{durable.DocumentChangeWrite{ID: 3, Content: doc.Content}, task}}, nil); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(ctx); err != nil {
		t.Fatal(err)
	}
	latest := open(false)
	if got, err := latest.Task(ctx, 2); err != nil || got == nil || got.State.Status != durable.TaskTerminal {
		t.Fatalf("terminal task %+v %v", got, err)
	}
	if got, err := latest.Document(ctx, 3, durable.CurrentDocumentPoint); err != nil || got == nil || got.Value["text"] != "new" {
		t.Fatalf("new base %+v %v", got, err)
	}
	if r, err := latest.Commit(ctx, [][]durable.StorageWrite{{durable.DocumentRetireWrite{ID: 3}}}, nil); err != nil || r.Stored != 1 {
		t.Fatalf("retire %+v %v", r, err)
	}
	if err := latest.Close(ctx); err != nil {
		t.Fatal(err)
	}
	retired := open(true)
	if got, err := retired.Document(ctx, 3, durable.CurrentDocumentPoint); err != nil || got != nil {
		t.Fatalf("retired document %+v %v", got, err)
	}
	if err := retired.Close(ctx); err != nil {
		t.Fatal(err)
	}
	before, err = os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, append(before, '{', '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if invalid, err := jsonl.Open(ctx, dir, jsonl.Options{}); err == nil {
		_ = invalid.Close(ctx)
		t.Fatal("accepted corrupt marker")
	}
}

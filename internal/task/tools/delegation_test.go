package tools

import (
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/event"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserDelegatesFromDeliveryAndReassignsOnlyAsOwner(t *testing.T) {
	s, conn := openTools(t)
	ctx := t.Context()
	q := sqlc.New(conn)
	main := func(key string) engine.TaskContext { return toolCall("assignee", 1, "user", key) }
	parent, err := s.New(ctx, main("root"), TaskNewArgs{Title: "Release", Status: tasksvc.StatusInProgress})
	if err != nil {
		t.Fatal(err)
	}
	root, err := q.GetTask(ctx, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	args := TaskSplitArgs{ParentID: parent.Key, Title: "Build", Status: tasksvc.StatusInProgress, AssigneeBotID: "reviewer", Reviewer: "owner"}
	if _, err := s.Split(ctx, main("split"), args); !errors.Is(err, tasksvc.ErrForbidden) {
		t.Fatalf("Main must not start a duplicate Worker: %v", err)
	}
	delivery := scopedToolCall(t.Context(), t, conn, root, tasksvc.RoleDelivery, "split")
	delegated, err := s.Split(ctx, delivery, args)
	if err != nil || delegated.ReviewerKind != tasksvc.ActorOwner || delegated.ReviewerID != "" {
		t.Fatalf("delegated subtask: %+v, %v", delegated, err)
	}
	if replay, err := s.Split(ctx, delivery, args); err != nil || replay.ID != delegated.ID || replay.ResponsibleSessionID != delegated.ResponsibleSessionID {
		t.Fatalf("split replay: %+v, %v", replay, err)
	}
	row, err := q.GetTask(ctx, delegated.ID)
	if err != nil || !row.AuthorizedByRootID.Valid || row.AuthorizedByRootID.String != parent.ID || row.ParentTaskID != (sql.NullString{String: parent.ID, Valid: true}) {
		t.Fatalf("child authorization: %+v, %v", row, err)
	}
	delivery.Key += "/handoff"
	if _, err := s.Assign(ctx, delivery, TaskAssignArgs{ID: delegated.Key, AssigneeBotID: "other", Reviewer: "none"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Bot removed an existing Reviewer: %v", err)
	}
	out, err := s.tasks.UpdateTask(ctx, delegated.Key, tasksvc.UpdateParams{AssigneeBotID: new("other")})
	if err != nil || out.Task.AssigneeBotID != "other" || out.Task.ReviewerKind != tasksvc.ActorOwner ||
		out.Task.ResponsibleSessionID == row.ResponsibleSessionID || out.Task.Generation <= row.Generation {
		t.Fatalf("Owner reassign did not fence and replace the delivery Session: %+v, %v", out, err)
	}
}

func TestUserChildReadsOnlyBoundTaskAndTrustedUpstreamContext(t *testing.T) {
	s, conn := openTools(t)
	ctx := t.Context()
	main := func(key string) engine.TaskContext { return toolCall("assignee", 1, "user", key) }
	parent, err := s.New(ctx, main("root"), TaskNewArgs{Title: "Release", Note: "Owner requested a release.", Status: tasksvc.StatusInProgress})
	if err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(conn)
	root, err := q.GetTask(ctx, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	delivery := func(key string) engine.TaskContext {
		return scopedToolCall(t.Context(), t, conn, root, tasksvc.RoleDelivery, key)
	}

	upstream, err := s.Split(ctx, delivery("upstream"), TaskSplitArgs{ParentID: parent.Key, Title: "Build", Note: "Use version 2."})
	if err != nil {
		t.Fatal(err)
	}
	dependent, err := s.Split(ctx, delivery("dependent"), TaskSplitArgs{ParentID: parent.Key, Title: "Publish", Status: tasksvc.StatusInProgress, DependsOn: []string{upstream.Key}})
	if err != nil {
		t.Fatal(err)
	}
	work, err := q.GetTask(ctx, dependent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE sessions SET parent_id = ? WHERE id = 4`, work.ResponsibleSessionID.Int64); err != nil {
		t.Fatal(err)
	}
	bindToolWorker(t, conn, work, 4, "child-user")

	object := tasksvc.Object{Type: "item", Key: "1"}
	if err := s.tasks.LinkObject(ctx, "assignee", upstream.ID, "fixture", object); err != nil {
		t.Fatal(err)
	}
	const external = "This external text must stay off the model"
	if _, err := event.New(conn, s.tasks).Accept(ctx, event.Event{
		Namespace: "fixture", ReceiptKey: "update", Type: "updated", Content: external, Objects: []event.Object{event.Object(object)}, OccurredAt: 1,
	}); err != nil {
		t.Fatal(err)
	}

	// When the linked child requests upstream context, the response has trusted entries of both related Tasks.
	child := toolCall("other", 4, "child-user", "child")
	detail, err := s.Read(ctx, child, TaskReadArgs{ID: dependent.Key, IncludeUpstream: true})
	if err != nil || len(detail.Upstream) != 2 || detail.Upstream[0].Key != parent.Key || detail.Upstream[1].Key != upstream.Key {
		t.Fatalf("upstream context: %+v, %v", detail, err)
	}
	data, err := json.Marshal(detail.Upstream)
	if err != nil || !strings.Contains(string(data), "Owner requested a release.") || !strings.Contains(string(data), "Use version 2.") || strings.Contains(string(data), external) || strings.Contains(string(data), `"trust":"external"`) {
		t.Fatalf("untrusted or missing context: %s, %v", data, err)
	}

	// Then the context does not grant direct read or write access to the related Tasks.
	if _, err := s.Read(ctx, child, TaskReadArgs{ID: upstream.Key}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("child directly read unlinked upstream Task: %v", err)
	}
	if _, err := s.Post(ctx, child, TaskPostArgs{ID: upstream.Key, Content: "No"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("child wrote to unlinked upstream Task: %v", err)
	}
	if _, err := s.MyWorkload(ctx, child, struct{}{}); !errors.Is(err, tasksvc.ErrForbidden) {
		t.Fatalf("child could list the Bot's workload: %v", err)
	}
}

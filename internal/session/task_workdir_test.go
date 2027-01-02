package session

import (
	"errors"
	"strconv"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func TestTaskInheritedChildWorkdir(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := startNative(t, "echo")
	svc := tasksvc.New(r.conn, nil)
	svc.ResolveWorkdir = r.service.engine.ResolveWorkdirPath
	first, next := t.TempDir(), t.TempDir()
	task, err := svc.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{AssigneeBotID: "bot", Title: "Task", Status: tasksvc.StatusInProgress, Workdir: &tasksvc.Workdir{RunnerID: "local", Path: first}})
	if err != nil {
		t.Fatal(err)
	}
	parent := task.ResponsibleSessionID.Int64
	ref, err := r.service.createExecution(ctx, parent, "bot", engine.Options{Model: engine.ModelRef{Provider: "faux", ModelID: "echo"}, ThinkingLevel: "off"})
	if err != nil {
		t.Fatal(err)
	}
	start, err := r.q.GetUnadmittedTaskWake(ctx, parent)
	if err != nil {
		t.Fatal(err)
	}
	call := engine.TaskContext{BotID: "bot", ConversationID: ref.ID, SourceRequestID: start.ID, Key: "bot/spawn"}
	args := NewArgs{Title: "Child", Message: "Review"}
	child, err := r.service.ToolSessionNew(ctx, call, args)
	if err != nil {
		t.Fatal(err)
	}
	id, err := strconv.ParseInt(child.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	row, err := r.q.GetSession(ctx, id)
	if err != nil || row.RunnerID != "local" || row.Cwd != first || row.WorkdirExplicit != 0 {
		t.Fatalf("child did not inherit Task: %+v %v", row, err)
	}
	if err := r.service.admit(ctx, taskInput(t, r, turnID(call.Key))); err != nil {
		t.Fatal(err)
	}
	if sub := awaitReceipt(t, r, turnID(call.Key)); sub.Status != "done" {
		t.Fatal(sub)
	}
	// Simulate an earlier generation's inherited Child after a Task directory change.
	if _, err := r.conn.ExecContext(ctx, "UPDATE tasks SET cwd=? WHERE id=?", next, task.ID); err != nil {
		t.Fatal(err)
	}
	if replay, err := r.service.ToolSessionNew(ctx, call, args); err != nil || replay.ID != child.ID {
		t.Fatalf("replay %+v: %v", replay, err)
	}
	call.Key = "bot/send"
	if _, err := r.service.ToolSessionSend(ctx, call, SendArgs{ID: child.ID, Message: "More"}); !errors.Is(err, ErrTaskConflict) {
		t.Errorf("send: %v", err)
	}
	if _, err := r.service.Send(ctx, "bot", row.ChannelKey, Message{ID: "web-stale", Content: "More"}); !errors.Is(err, ErrTaskConflict) {
		t.Errorf("web: %v", err)
	}
	if err := r.service.Continue(ctx, "bot", id, "continue-stale"); !errors.Is(err, ErrTaskConflict) {
		t.Errorf("continue: %v", err)
	}
	if _, err := r.service.ToolSessionFork(ctx, call, ForkArgs{ID: child.ID, Message: "Fork"}); !errors.Is(err, ErrTaskConflict) {
		t.Errorf("fork: %v", err)
	}
	if _, err := r.service.SetWorkdir(ctx, "bot", id, first); err != nil {
		t.Fatal(err)
	}
	if _, err := r.service.ToolSessionSend(ctx, call, SendArgs{ID: child.ID, Message: "More"}); err != nil {
		t.Fatal(err)
	}
	if stored, err := r.q.GetTask(ctx, task.ID); err != nil || stored.Cwd != next {
		t.Errorf("child changed Task cwd: %q, %v", stored.Cwd, err)
	}
}

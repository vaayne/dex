package tools

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/vaayne/dex/internal/runner"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func TestTaskWorkdirToolReplayAndAuthority(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, conn := openTools(t)
	p := runner.NewLocalProvider(t.TempDir(), t.TempDir())
	t.Cleanup(func() { _ = p.Close(context.Background()) })
	h, err := p.Open(ctx, "assignee", "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close(context.Background()) }()
	s.tasks.ResolveWorkdir = func(ctx context.Context, _, _, path string) (string, error) {
		return runner.ResolveWorkdirPath(ctx, h, path)
	}
	main := toolCall("assignee", 1, "user", "create")
	w := &tasksvc.Workdir{RunnerID: "local", Path: t.TempDir()}
	args := TaskNewArgs{Title: "Deliver", Status: tasksvc.StatusInProgress, Workdir: w}
	info, err := s.New(ctx, main, args)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(w.Path); err != nil {
		t.Fatal(err)
	}
	if replay, err := s.New(ctx, main, args); err != nil || replay.ID != info.ID {
		t.Fatalf("new replay: %+v %v", replay, err)
	}
	update := TaskUpdateArgs{ID: info.ID, Workdir: &tasksvc.Workdir{RunnerID: "local", Path: t.TempDir()}}
	main.Key = "assignee/change"
	if _, err := s.Update(ctx, main, update); !errors.Is(err, tasksvc.ErrConflict) {
		t.Fatalf("queued decision: %v", err)
	}
	if _, err := s.Update(ctx, toolCall("reviewer", 2, "reviewer-user", "other"), update); !errors.Is(err, tasksvc.ErrForbidden) {
		t.Fatalf("other: %v", err)
	}
	if _, err := conn.ExecContext(ctx, "UPDATE sessions SET execution_id=123 WHERE id=?", info.ResponsibleSessionID); err != nil {
		t.Fatal(err)
	}
	wake, err := s.q.GetUnadmittedTaskWake(ctx, info.ResponsibleSessionID)
	if err != nil {
		t.Fatal(err)
	}
	delivery := toolCall("assignee", 123, wake.ID, "delivery")
	for i := range 2 {
		result, err := s.Update(ctx, delivery, update)
		if err != nil || result.nativeCwd == nil || *result.nativeCwd != update.Workdir.Path {
			t.Fatalf("delivery update %d: %+v %v", i, result, err)
		}
		if i == 0 {
			if err := os.Remove(update.Workdir.Path); err != nil {
				t.Fatal(err)
			}
		}
	}
}

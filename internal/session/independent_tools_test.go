package session

import (
	"errors"
	"strconv"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func TestUserMainQueuesIndependentSessionInput(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	parent, call := taskParent(t, r)
	ctx := t.Context()
	target, err := r.q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: "bot", ChannelKey: "chat:standalone"})
	if err != nil {
		t.Fatal(err)
	}
	args := SendArgs{ID: strconv.FormatInt(target.ID, 10), Message: "independent work", Mode: "queue"}

	// When Main sends from an Owner turn, replay returns the same target.
	for range 2 {
		got, err := r.service.ToolSessionSend(ctx, call, args)
		if err != nil || got.ID != args.ID {
			t.Fatalf("Main could not queue independent work: %+v, %v", got, err)
		}
	}
	// Then no parent or external route is added.
	got, err := r.q.GetSession(ctx, target.ID)
	if err != nil || got.ParentID.Valid {
		t.Fatalf("target changed parent: %+v, %v", got, err)
	}
	sub, err := r.q.GetSubmission(ctx, turnID(call.Key))
	if err != nil || sub.ParentRequestID.String != call.SourceRequestID || sub.Origin != "" || sub.WhenBusy != "followUp" {
		t.Fatalf("independent receipt: %+v, %v", sub, err)
	}

	call.Key = "bot/independent-steer"
	args.Mode = "steer"
	if _, err := r.service.ToolSessionSend(ctx, call, args); err == nil {
		t.Fatal("independent work accepted steer")
	}
	inputs := pairedToolInputs(t, r, parent)
	for _, input := range []struct {
		id, source, origin string
	}{
		{"system", db.SourceChild, ""},
		{"unaccepted", db.SourceUser, "unsupported:unaccepted"},
		{"accepted", db.SourceUser, "telegram:7"},
	} {
		if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
			ID: input.id, SessionID: parent, Source: input.source, Origin: input.origin, ChannelContext: inputs[input.origin], Content: "request", Attachments: "null",
		}); err != nil {
			t.Fatal(err)
		}
	}
	args.Mode = "queue"
	for _, source := range []string{"system", "unaccepted"} {
		call.Key, call.SourceRequestID = "bot/deny-"+source, source
		if _, err := r.service.ToolSessionSend(ctx, call, args); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s could relay work: %v", source, err)
		}
	}
	call.Key, call.SourceRequestID = "bot/accepted", "accepted"
	if _, err := r.service.ToolSessionSend(ctx, call, args); err != nil {
		t.Fatalf("accepted channel could not send: %v", err)
	}
	call.Key, args.ID = "bot/self", strconv.FormatInt(parent, 10)
	if _, err := r.service.ToolSessionSend(ctx, call, args); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Main could send to itself: %v", err)
	}
}

func TestUserMainStopsOnlyTheCurrentManagedGeneration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := startNative(t, "echo")
	tasks := tasksvc.New(r.conn, nil)
	r.service.ConfigureTasks(tasks)
	main, call := taskParent(t, r)
	delivery, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "bot", Title: "Managed work", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: "task-status-wake", SessionID: main, Source: db.SourceWake, Content: "Task report", Attachments: "null",
	}); err != nil {
		t.Fatal(err)
	}
	call.Key, call.SourceRequestID = "bot/managed-stop", "task-status-wake"
	args := StopArgs{Session: strconv.FormatInt(delivery.ResponsibleSessionID.Int64, 10)}

	// When Main uses Stop during a system wake, the Task records the actual actor.
	if _, err := r.service.ToolSessionStop(ctx, call, args); err != nil {
		t.Fatal(err)
	}
	var actor, bot string
	if err := r.conn.QueryRowContext(ctx, `SELECT actor_kind, actor_bot_id FROM task_entries WHERE task_id = ? AND content = 'Task stopped'`, delivery.ID).Scan(&actor, &bot); err != nil || actor != "bot" || bot != "bot" {
		t.Fatalf("stop actor = (%q, %q), %v", actor, bot, err)
	}

	// Then replay of that tool cannot stop a later delivery of the Task.
	if _, err := tasks.UpdateTask(ctx, delivery.ID, tasksvc.UpdateParams{Status: new(tasksvc.StatusInProgress)}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.service.ToolSessionStop(ctx, call, args); err != nil {
		t.Fatal(err)
	}
	current, err := r.q.GetTask(ctx, delivery.ID)
	if err != nil || current.Status != tasksvc.StatusInProgress || current.Generation <= delivery.Generation {
		t.Fatalf("replayed Stop changed the next delivery: %+v, %v", current, err)
	}
}

func TestUserStoppingManagedTaskWithdrawsItsQueuedFork(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := startNative(t, "echo")
	tasks := tasksvc.New(r.conn, nil)
	r.service.ConfigureTasks(tasks)
	_, call := taskParent(t, r)
	delivery, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "bot", Title: "Fork managed work", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	sid := delivery.ResponsibleSessionID.Int64
	wake, err := r.q.GetUnadmittedTaskWake(ctx, sid)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.service.admit(ctx, taskInput(t, r, wake.ID)); err != nil {
		t.Fatal(err)
	}
	awaitReceipt(t, r, wake.ID)

	// When Main forks the delivery, then stops the Task before the fork is admitted.
	call.Key = "bot/managed-fork"
	target := strconv.FormatInt(sid, 10)
	fork, err := r.service.ToolSessionFork(ctx, call, ForkArgs{ID: target, Message: "queued fork work"})
	if err != nil || fork.ID == target || fork.ID == "" {
		t.Fatalf("managed fork: %+v, %v", fork, err)
	}
	forkTurn := turnID(call.Key)
	call.Key = "bot/stop-before-fork-admission"
	if _, err := r.service.ToolSessionStop(ctx, call, StopArgs{Session: target}); err != nil {
		t.Fatal(err)
	}
	// Then there is no queued old-generation execution in the fork.
	sub, err := r.q.GetSubmission(ctx, forkTurn)
	if err != nil || sub.Status != "unanswered" || sub.Reason.String != "stopped" || sub.AdmittedAt.Valid {
		t.Fatalf("fork turn after Stop: %+v, %v", sub, err)
	}
}

func TestUserStopsManagedForkDescendantsAfterItsFirstTurn(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := startNative(t, "echo")
	tasks := tasksvc.New(r.conn, nil)
	r.service.ConfigureTasks(tasks)
	mainID, main := taskParent(t, r)
	delivery, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "bot", Title: "Fork with child", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	sid := delivery.ResponsibleSessionID.Int64
	wake, err := r.q.GetUnadmittedTaskWake(ctx, sid)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.service.admit(ctx, taskInput(t, r, wake.ID)); err != nil {
		t.Fatal(err)
	}
	awaitReceipt(t, r, wake.ID)
	target := strconv.FormatInt(sid, 10)
	main.Key = "bot/managed-fork-descendant"
	fork, err := r.service.ToolSessionFork(ctx, main, ForkArgs{ID: target, Message: "fork starts a child"})
	if err != nil {
		t.Fatal(err)
	}
	forkTurn := turnID(main.Key)
	forkSub := receipt(t, r, forkTurn)
	forkRow, err := r.q.GetSession(ctx, forkSub.SessionID)
	if err != nil || strconv.FormatInt(forkRow.ID, 10) != fork.ID || !forkRow.ExecutionID.Valid {
		t.Fatalf("managed fork: %+v, %v", forkRow, err)
	}

	// While the first fork turn is pending, dispatch a descendant through session_new.
	childCall := engine.TaskContext{BotID: "bot", ConversationID: forkRow.ExecutionID.Int64, SourceRequestID: forkTurn, Key: "bot/fork-child"}
	if _, err := r.service.ToolSessionNew(ctx, childCall, NewArgs{Title: "Fork child", Message: "queued child"}); err != nil {
		t.Fatal(err)
	}
	if err := r.service.admit(ctx, taskInput(t, r, forkTurn)); err != nil {
		t.Fatal(err)
	}
	awaitReceipt(t, r, forkTurn)
	if result := receipt(t, r, "result:"+forkTurn); result.SessionID != mainID {
		t.Fatalf("fork answer routed to Session %d, want Main %d", result.SessionID, mainID)
	}
	main.Key = "bot/stop-task-with-fork-child"
	if _, err := r.service.ToolSessionStop(ctx, main, StopArgs{Session: target}); err != nil {
		t.Fatal(err)
	}
	// The child must be stopped even though the fork's first turn already finished.
	sub := receipt(t, r, turnID(childCall.Key))
	if sub.Status != "unanswered" || sub.Reason.String != "stopped" {
		t.Fatalf("child escaped the Task generation fence: %+v", sub)
	}
	// A later generation reuses its delivery Session even if the Owner links the old fork.
	if _, err := r.q.LinkTaskSession(ctx, sqlc.LinkTaskSessionParams{TaskID: delivery.ID, SessionID: forkRow.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := tasks.UpdateTask(ctx, delivery.ID, tasksvc.UpdateParams{Status: new(tasksvc.StatusInProgress)}); err != nil {
		t.Fatal(err)
	}
	current, err := r.q.GetTask(ctx, delivery.ID)
	if err != nil || current.ResponsibleSessionID.Int64 != sid || current.Generation <= delivery.Generation {
		t.Fatalf("new generation reused the old fork: %+v, %v", current, err)
	}
	main.Key = "bot/send-old-fork"
	if _, err := r.service.ToolSessionSend(ctx, main, SendArgs{ID: fork.ID, Message: "restart old generation"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("send to retired managed fork = %v, want not found", err)
	}
}

func TestUserCannotSendOrControlRetiredTaskDeliveryAsChat(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := startNative(t, "echo")
	tasks := tasksvc.New(r.conn, nil)
	r.service.ConfigureTasks(tasks)
	_, main := taskParent(t, r)
	delivery, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "bot", Title: "Retired delivery", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	ordinary, err := r.q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: "bot", ChannelKey: "chat:linked-only"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.LinkTaskSession(ctx, sqlc.LinkTaskSessionParams{TaskID: delivery.ID, SessionID: ordinary.ID}); err != nil {
		t.Fatal(err)
	}
	retired := strconv.FormatInt(delivery.ResponsibleSessionID.Int64, 10)
	if _, err := r.service.ToolSessionStop(ctx, main, StopArgs{Session: retired}); err != nil {
		t.Fatal(err)
	}

	main.Key = "bot/send-linked-only"
	if _, err := r.service.ToolSessionSend(ctx, main, SendArgs{ID: strconv.FormatInt(ordinary.ID, 10), Message: "ordinary linked chat"}); err != nil {
		t.Fatalf("link alone restricted ordinary chat: %v", err)
	}
	main.Key = "bot/send-retired"
	if _, err := r.service.ToolSessionSend(ctx, main, SendArgs{ID: retired, Message: "bypass Stop"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("send to retired delivery = %v, want not found", err)
	}
	main.Key = "bot/control-retired"
	if _, err := r.service.ToolSessionStop(ctx, main, StopArgs{Session: retired}); !errors.Is(err, ErrNotFound) {
		t.Errorf("standalone control of retired delivery = %v, want not found", err)
	}
}

func TestUserIndependentRequestCannotReportToTargetsMain(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()
	_, main := taskParent(t, r)
	target, err := r.q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: "bot", ChannelKey: "chat:report-target"})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := r.service.createExecution(ctx, target.ID, target.BotID, engine.Options{Model: engine.ModelRef{Provider: "faux", ModelID: "echo"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.service.ToolSessionSend(ctx, main, SendArgs{ID: strconv.FormatInt(target.ID, 10), Message: "independent request"}); err != nil {
		t.Fatal(err)
	}
	call := engine.TaskContext{BotID: target.BotID, ConversationID: ref.ID, SourceRequestID: turnID(main.Key), Key: "bot/try-independent-report"}
	if _, err := r.service.ToolReportParent(ctx, call, ReportParentArgs{Content: "private result"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("independent request could issue a final report: %v", err)
	}
}

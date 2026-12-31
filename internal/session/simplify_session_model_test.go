package session

import (
	"database/sql"
	"errors"
	"testing"
	"uuid"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func TestUserTaskNonActiveStatesNeverBlockMessagesOrAnswers(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status string
	}{
		{name: "in_review", status: tasksvc.StatusInReview},
		{name: "ready", status: tasksvc.StatusReady},
		{name: "done", status: tasksvc.StatusDone},
		{name: "cancelled", status: tasksvc.StatusCancelled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			r := startNative(t, "echo")
			tasks := tasksvc.New(r.conn, nil)
			r.service.ConfigureTasks(tasks)

			// Given a Task delivery Session that asked a question while in progress, then moved to a non-active state.
			task, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
				AssigneeBotID: "bot", Title: "Review item", Status: tasksvc.StatusInProgress,
			})
			if err != nil {
				t.Fatal(err)
			}
			sessionID := task.ResponsibleSessionID.Int64
			conv, err := r.q.GetSession(ctx, sessionID)
			if err != nil {
				t.Fatal(err)
			}
			// Settle the initial Task wake so the delivery session is idle and has an open question.
			wake, err := r.q.GetUnadmittedTaskWake(ctx, sessionID)
			if err != nil {
				t.Fatal(err)
			}
			ref, err := r.service.createExecution(ctx, sessionID, "bot", engine.Options{
				Model: engine.ModelRef{Provider: "faux", ModelID: "echo"}, ThinkingLevel: "off",
			})
			if err != nil {
				t.Fatal(err)
			}
			qInfo, err := r.service.ToolAskUser(ctx, engine.TaskContext{
				BotID: "bot", ConversationID: ref.ID, SourceRequestID: wake.ID, Key: "bot/ask-old",
			}, AskUserArgs{Question: "Approve plan?", Options: []string{"Yes", "No"}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.conn.ExecContext(ctx, `UPDATE submissions SET status = 'done', settled_at = 1 WHERE id = ?`, wake.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := r.conn.ExecContext(ctx, `UPDATE tasks SET status = ? WHERE id = ?`, tc.status, task.ID); err != nil {
				t.Fatal(err)
			}

			// When the Owner answers the old question and sends a regular follow-up message.
			answerID := uuid.NewV7().String()
			if _, err := r.service.Send(ctx, "bot", conv.ChannelKey, Message{
				ID: answerID, Content: "Yes", AnswersQuestion: qInfo.ID,
			}); err != nil {
				t.Fatalf("answer old question in %s: %v", tc.name, err)
			}
			awaitReceipt(t, r, answerID)

			msgID := uuid.NewV7().String()
			if _, err := r.service.Send(ctx, "bot", conv.ChannelKey, Message{
				ID: msgID, Content: "normal follow-up",
			}); err != nil {
				t.Fatalf("send plain message in %s: %v", tc.name, err)
			}
			got := awaitReceipt(t, r, msgID)
			if got.Status != "done" {
				t.Fatalf("plain message status in %s = %q (%s), want done", tc.name, got.Status, got.Reason.String)
			}
		})
	}
}

func TestUserStopInReviewDoesNotFenceTask(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := startNative(t, "echo")
	tasks := tasksvc.New(r.conn, nil)
	r.service.ConfigureTasks(tasks)

	// Given a Task in in_review whose responsible Session is still linked.
	task, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "bot", Title: "Ready for review", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := task.ResponsibleSessionID.Int64
	if _, err := r.conn.ExecContext(ctx, `UPDATE tasks SET status = ? WHERE id = ?`, tasksvc.StatusInReview, task.ID); err != nil {
		t.Fatal(err)
	}

	// When the Owner clicks Stop on that Session.
	if err := r.service.Stop(ctx, "bot", sessionID, nil); err != nil {
		t.Fatalf("Stop in in_review: %v", err)
	}

	// Then the Task is not stopped or fenced.
	after, err := r.q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != tasksvc.StatusInReview || after.Generation != task.Generation {
		t.Fatalf("task mutated by in_review Stop: status=%q gen=%d (want in_review/%d)",
			after.Status, after.Generation, task.Generation)
	}
}

func TestChannelStopCommandFencesActiveDeliveryTask(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := startNative(t, "echo")
	tasks := tasksvc.New(r.conn, nil)
	r.service.ConfigureTasks(tasks)
	bindTestChannelPolicy(r.service)

	// Given an active in_progress Task with a responsible delivery Session and a pending /stop command row.
	task, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "bot", Title: "Channel stop delivery", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := task.ResponsibleSessionID.Int64
	conv, err := r.q.GetSession(ctx, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.service.Main(ctx, "bot"); err != nil {
		t.Fatal(err)
	}
	const sourceKey = "telegram:chat:1:stop-delivery"
	if err := r.q.CreateChannelCommand(ctx, sqlc.CreateChannelCommandParams{
		ChannelID: "bot", SourceKey: sourceKey, Peer: "telegram:1", ChannelKey: conv.ChannelKey, Command: "/stop",
	}); err != nil {
		t.Fatal(err)
	}

	// When a channel /stop command targets that delivery Session.
	if err := r.service.StopChannelCommand(ctx, "bot", sessionID, sourceKey, "Stopped"); err != nil {
		t.Fatalf("StopChannelCommand on delivery session: %v", err)
	}

	// Then the Task is atomically fenced and returned to ready, and the command receipt is saved.
	after, err := r.q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != tasksvc.StatusReady || after.ResponsibleSessionID.Valid || after.Generation != task.Generation+1 {
		t.Fatalf("task after channel /stop = status=%q responsible=%v gen=%d, want ready/null/%d",
			after.Status, after.ResponsibleSessionID, after.Generation, task.Generation+1)
	}
	cmd, err := r.q.GetChannelCommand(ctx, sourceKey)
	if err != nil || cmd.Answer != "Stopped" {
		t.Fatalf("channel command receipt = %q, %v; want %q", cmd.Answer, err, "Stopped")
	}
}

func TestUserSteersInProgressDeliveryAndRetriesAcrossReviewTransition(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := startNative(t, "echo")
	tasks := tasksvc.New(r.conn, nil)
	r.service.ConfigureTasks(tasks)

	// Given an active in_progress Task delivery Session.
	task, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "bot", Title: "Active delivery", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := task.ResponsibleSessionID.Int64
	conv, err := r.q.GetSession(ctx, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	// Clear the initial wake so we can test steer and idempotent retry cleanly.
	if _, err := r.conn.ExecContext(ctx, `UPDATE submissions SET status = 'done', settled_at = 1 WHERE session_id = ?`, sessionID); err != nil {
		t.Fatal(err)
	}

	// When the Owner sends a steer message while the Task is in_progress.
	steerID := uuid.NewV7().String()
	steerMsg := Message{ID: steerID, Content: "adjust course", WhenBusy: "steer"}
	if _, err := r.service.Send(ctx, "bot", conv.ChannelKey, steerMsg); err != nil {
		t.Fatalf("steer in_progress delivery: %v", err)
	}
	got := awaitReceipt(t, r, steerID)
	if got.Status != "done" {
		t.Fatalf("steer status = %q (%s), want done", got.Status, got.Reason.String)
	}

	// And when the Task transitions to in_review, retrying the same message ID succeeds idempotently.
	if _, err := r.conn.ExecContext(ctx, `UPDATE tasks SET status = ? WHERE id = ?`, tasksvc.StatusInReview, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.service.Send(ctx, "bot", conv.ChannelKey, steerMsg); err != nil {
		t.Fatalf("idempotent retry after in_review transition: %v", err)
	}
}

func TestUserStaleGenerationBackgroundInputsRemainFenced(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := startNative(t, "echo")
	tasks := tasksvc.New(r.conn, nil)

	// Given a Task whose generation was bumped (fencing prior generation inputs).
	task, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "bot", Title: "Fenced work", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := task.ResponsibleSessionID.Int64
	conv, err := r.q.GetSession(ctx, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	// When stale-generation background inputs are bound before a generation bump,
	// checkRunScope fences them after the generation advances.
	wake, err := r.q.GetUnadmittedTaskWake(ctx, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	staleSubs := []sqlc.Submission{wake}
	for _, src := range []string{db.SourceChild, db.SourceWake} {
		id := "stale-" + src
		if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
			ID: id, SessionID: sessionID, Content: "late", Attachments: "[]", Source: src, CreatedAt: 1,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.q.BindTaskInput(ctx, sqlc.BindTaskInputParams{
			ID: id, TaskID: task.ID, Generation: task.Generation,
		}); err != nil {
			t.Fatal(err)
		}
		sub, err := r.q.GetSubmission(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		staleSubs = append(staleSubs, sub)
	}
	if _, err := r.conn.ExecContext(ctx, `UPDATE tasks SET generation = generation + 1 WHERE id = ?`, task.ID); err != nil {
		t.Fatal(err)
	}
	for _, sub := range staleSubs {
		if err := checkRunScope(ctx, r.q, conv, sub); !errors.Is(err, ErrTaskConflict) {
			t.Fatalf("source %s: checkRunScope = %v, want ErrTaskConflict", sub.Source, err)
		}
	}

	// Whereas a user submission is never blocked by checkRunScope.
	userID := "user-live"
	if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: userID, SessionID: sessionID, Content: "hello", Attachments: "[]", Origin: "web", Source: db.SourceUser, CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	userSub, err := r.q.GetSubmission(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkRunScope(ctx, r.q, conv, userSub); err != nil {
		t.Fatalf("user submission blocked by checkRunScope: %v", err)
	}
}

func TestUserAutomationChatDoesNotTriggerSkipBusy(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := startNative(t, "echo")

	// Given a reuse Automation that owns a Session where the Owner currently has a pending user message.
	conv, err := r.q.EnsureSession(ctx, sqlc.EnsureSessionParams{
		BotID: "bot", ChannelKey: "chat:auto-overlap", CreatedAt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.ExecContext(ctx, `INSERT INTO automations (id,bot_id,name,prompt,schedule,time_zone,session,enabled,created_at,updated_at) VALUES ('auto-overlap','bot','Overlap','check','{}','UTC','reuse',1,1,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.ExecContext(ctx, `INSERT INTO automation_runs (id,automation_id,status,created_at,session_id) VALUES ('run-1','auto-overlap','started',1,?)`, conv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: "owner-pending", SessionID: conv.ID, Content: "owner chatting", Attachments: "[]", Origin: "web", Source: db.SourceUser, CreatedAt: 2,
	}); err != nil {
		t.Fatal(err)
	}
	auto, err := r.q.GetAutomation(ctx, sqlc.GetAutomationParams{ID: "auto-overlap", BotID: "bot"})
	if err != nil {
		t.Fatal(err)
	}

	// When ResolveAutomation checks for overlap, it does not skip as busy because no automation run is pending.
	_, _, skip, err := ResolveAutomation(ctx, r.q, auto)
	if err != nil {
		t.Fatal(err)
	}
	if skip == RoutineSkipBusy {
		t.Fatalf("ResolveAutomation skipped with %q while only a user message was pending", skip)
	}
}

func TestUserAutomationSessionStatusFollowsOwnerMessage(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	c := Session{
		ChannelKey:   "chat:routine-status",
		AutomationID: "auto-status",
		Ended:        "done",
		EndedAt:      100,
		SeenAt:       50,
	}
	if got := r.service.Status(c); got.State != "" {
		t.Fatalf("automation session without owner message status = %+v, want idle", got)
	}
	c.HasOwnerMessage = true
	if got := r.service.Status(c); got.State != StatusDone {
		t.Fatalf("automation session with owner message status = %+v, want done", got)
	}
}

func TestUserSendsWebMessageToHistoricalTelegramSessionWithoutOutbox(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := startNative(t, "echo")

	// Given an existing historical Telegram session.
	if _, err := r.q.EnsureSession(ctx, sqlc.EnsureSessionParams{
		BotID: "bot", ChannelKey: "telegram:77", CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}

	// When the Owner sends a Web message to it via Send.
	msgID := uuid.NewV7().String()
	if _, err := r.service.Send(ctx, "bot", "telegram:77", Message{ID: msgID, Content: "web follow-up"}); err != nil {
		t.Fatalf("Send to historical telegram session: %v", err)
	}
	got := awaitReceipt(t, r, msgID)
	if got.Status != "done" {
		t.Fatalf("status = %q (%s), want done", got.Status, got.Reason.String)
	}

	// Then no outbox_messages row is created for external delivery.
	var outbox int
	if err := r.conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages WHERE source_submission_id = ?`, msgID).Scan(&outbox); err != nil {
		t.Fatal(err)
	}
	if outbox != 0 {
		t.Fatalf("outbox_messages = %d, want 0", outbox)
	}
}

func TestUserDreamSessionRemainsIsolated(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := startNative(t, "echo")

	// Given a Dream-owned session with an active dream submission.
	conv, err := r.q.EnsureSession(ctx, sqlc.EnsureSessionParams{
		BotID: "bot", ChannelKey: "chat:dream-isolated", CreatedAt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.ExecContext(ctx, `UPDATE sessions SET execution_id = 999 WHERE id = ?`, conv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: "dream-run-1", SessionID: conv.ID, Content: "consolidate", Attachments: "[]", Source: db.SourceDream, CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	dreamCtx := engine.TaskContext{BotID: "bot", ConversationID: 999, SourceRequestID: "dream-run-1", Key: "bot/dream-op"}

	// Then external writes, settings changes, delegation, and privileged tools are all denied.
	if _, err := r.service.Send(ctx, "bot", conv.ChannelKey, Message{ID: uuid.NewV7().String(), Content: "hi"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Send to dream = %v, want ErrNotFound", err)
	}
	if err := r.service.SetSession(ctx, "bot", conv.ID, Settings{Provider: "faux", ModelID: "echo"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetSession on dream = %v, want ErrNotFound", err)
	}
	if _, err := r.service.SetWorkdir(ctx, "bot", conv.ID, t.TempDir()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetWorkdir on dream = %v, want ErrNotFound", err)
	}
	if _, err := r.service.SetRunner(ctx, "bot", conv.ID, "local"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetRunner on dream = %v, want ErrNotFound", err)
	}
	if _, err := r.service.sessionParent(ctx, dreamCtx); err == nil {
		t.Fatal("sessionParent allowed dream delegation")
	}
	if err := r.service.ToolBotCaller(ctx, dreamCtx, false); err == nil {
		t.Fatal("ToolBotCaller allowed dream read")
	}
	if _, err := r.service.ChannelToolCaller(ctx, dreamCtx); err == nil {
		t.Fatal("ChannelToolCaller allowed dream")
	}
	if _, err := r.service.ToolAskUser(ctx, dreamCtx, AskUserArgs{Question: "q?", Options: []string{"a", "b"}}); err == nil {
		t.Fatal("ToolAskUser allowed dream")
	}
	if _, err := r.service.ToolNotify(ctx, dreamCtx, NotifyUserArgs{Content: "notice"}); err == nil {
		t.Fatal("ToolNotify allowed dream")
	}
	if ok, err := AutomationTargetEligible(ctx, r.q, conv, "bot"); err != nil || ok {
		t.Fatalf("AutomationTargetEligible on dream = (%v, %v), want false", ok, err)
	}
	if _, err := r.service.LiveState(ctx, "bot", conv.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LiveState exposed dream: %v", err)
	}
	if _, err := r.q.GetSessionDetails(ctx, sqlc.GetSessionDetailsParams{ID: conv.ID, BotID: "bot"}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GetSessionDetails exposed dream session: %v", err)
	}
}

package session

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func savedCLIContext(t *testing.T, r *nativeTest, id int64) {
	t.Helper()
	if _, err := r.conn.ExecContext(t.Context(), `INSERT INTO cli_bindings(session_id,provider_id,host_key,external_id,seen_input) VALUES (?, 'oar', 'host', 'saved', 12)`, id); err != nil {
		t.Fatal(err)
	}
}

func TestUserGetsOneChildResultAfterCLIDrop(t *testing.T) {
	for _, scenario := range []string{"long answer", "failure", "reported before", "reported after", "question", "missing anchor"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			// Given a delegated turn with a saved CLI session.
			ctx := t.Context()
			rt := newReportedTurn(t)
			r := rt.r
			savedCLIContext(t, r, rt.child)
			wake := "cli-resume:" + rt.turn
			if scenario == "reported before" {
				rt.report(t, nil)
			}
			if scenario == "missing anchor" {
				if _, err := r.q.SetCliSeenInput(ctx, sqlc.SetCliSeenInputParams{SessionID: rt.child}); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "question" {
				if _, err := r.conn.ExecContext(ctx, "UPDATE submissions SET origin='telegram:42' WHERE id='delegation'"); err != nil {
					t.Fatal(err)
				}
			}
			// When the Runner disconnects, defer the parent result until the wake settles.
			rt.settle(t, rt.turn, engine.Outcome{Status: "unanswered", Reason: engine.CLIRunnerDropped})
			if scenario == "reported before" || scenario == "missing anchor" {
				if _, err := r.q.GetSubmission(ctx, wake); !errors.Is(err, sql.ErrNoRows) || len(rt.inputs(t)) != 1 {
					t.Fatalf("unexpected continuation or parent result: %v %v", err, rt.inputs(t))
				}
				return
			}
			if got := rt.inputs(t); len(got) != 0 {
				t.Fatal(got)
			}
			call := engine.TaskContext{BotID: "bot", ConversationID: 202, Key: "bot/continued", SourceRequestID: wake, RunInputIDs: []string{wake}}
			event := engine.Outcome{Status: "done", AnswerID: 55, Answer: "completed"}
			want := "result:" + rt.turn
			var question QuestionInfo
			var err error
			switch scenario {
			case "long answer":
				event.Answer = strings.Repeat("x", textLimit) + "tail"
			case "reported after":
				want, err = r.service.ToolReportParent(ctx, call, ReportParentArgs{Content: "reported"})
				if err != nil {
					t.Fatal(err)
				}
				event = engine.Outcome{Status: "unanswered", Reason: engine.CLIRunnerDropped}
			case "failure":
				event = engine.Outcome{Status: "unanswered", Reason: "failed"}
			case "question":
				question, err = r.service.ToolAskUser(ctx, call, AskUserArgs{Question: "Proceed?", Options: []string{"Yes", "No"}})
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := r.service.settle(ctx, wake, event); err != nil {
				t.Fatal(err)
			}
			// Then the parent can read the original turn and receives only one result.
			if got := rt.inputs(t); len(got) != 1 || got[0] != want {
				t.Fatalf("parent inputs %v, want %s", got, want)
			}
			latest, err := r.q.LatestTurn(ctx, rt.child)
			if err != nil || latest.ID != rt.turn || latest.Status != event.Status {
				t.Fatalf("latest %+v %v", latest, err)
			}
			switch scenario {
			case "reported after":
				if _, err := r.q.GetTurn(ctx, wake); err != nil {
					t.Fatal(err)
				}
			case "long answer":
				parent := engine.TaskContext{BotID: "bot", ConversationID: 101, SourceRequestID: "delegation"}
				args := ReadArgs{ID: strconv.FormatInt(rt.child, 10)}
				page, err := r.service.ToolSessionRead(ctx, parent, args)
				if err != nil || len(page.Turns) != 1 || page.Turns[0].Turn != rt.turn || page.Turns[0].Outcome != "done" {
					t.Fatalf("turns %d: %v", len(page.Turns), err)
				}
				args.Turn, args.Offset = rt.turn, textLimit
				page, err = r.service.ToolSessionRead(ctx, parent, args)
				if err != nil || page.Text != "tail" {
					t.Fatalf("tail %q %v", page.Text, err)
				}
			case "question":
				row, _, err := r.service.QuestionAnswerableFromChannel(ctx, r.q, "bot", "telegram:42", ChannelContext{}, question.ID)
				if err != nil || row.SourceSubmissionID != rt.turn {
					t.Fatalf("question %+v %v", row, err)
				}
				msg, err := r.q.GetOutboxMessage(ctx, "question:"+question.ID)
				if err != nil || msg.Peer != "telegram:42" || !strings.Contains(msg.Body, "Proceed?") {
					t.Fatalf("question message %+v %v", msg, err)
				}
			}
		})
	}
}

func TestUserTaskWaitsForCLIWithoutStalling(t *testing.T) {
	for _, scenario := range []string{"offline", "review before", "review after", "fenced"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			// Given a Task delivery whose only input loses its Runner.
			ctx := t.Context()
			r := startNative(t, "echo")
			taskParent(t, r)
			tasks := tasksvc.New(r.conn, nil)
			task, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{AssigneeBotID: "bot", Title: "Check", Status: tasksvc.StatusInProgress})
			if err != nil {
				t.Fatal(err)
			}
			id := task.ResponsibleSessionID.Int64
			savedCLIContext(t, r, id)
			orig, err := r.q.GetUnadmittedTaskWake(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			review := func(src sqlc.Submission) {
				t.Helper()
				conv, err := r.q.GetSession(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				actor, err := tasksvc.BotForInput(ctx, r.q, conv, src, src.ID)
				if err != nil {
					t.Fatal(err)
				}
				current, err := r.q.GetTask(ctx, task.ID)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := tasksvc.NewLedger(r.q).TransitionStatus(ctx, actor, src.Source, current, tasksvc.StatusInReview, "Verified", time.Now().UnixMilli()); err != nil {
					t.Fatal(err)
				}
			}
			switch scenario {
			case "review before":
				review(orig)
			case "fenced":
				if _, err := tasks.StopDeliverySession(ctx, "bot", id); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := r.service.settleInput(ctx, orig.ID, engine.Outcome{Status: "unanswered", Reason: engine.CLIRunnerDropped}); err != nil {
				t.Fatal(err)
			}
			wake, err := r.q.GetSubmission(ctx, "cli-resume:"+orig.ID)
			if scenario == "review before" || scenario == "fenced" {
				if !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("unexpected wake %+v %v", wake, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			// When the Runner stays offline for three hours, keep the same delivery.
			later := time.Now().Add(3 * time.Hour)
			if err := tasks.ReconcileDue(ctx, later); err != nil {
				t.Fatal(err)
			}
			current, err := r.q.GetTask(ctx, task.ID)
			if err != nil || current.NextCheckAt.Int64 <= later.UnixMilli() || current.AttentionReason != "" || current.Generation != task.Generation || current.ResponsibleSessionID != task.ResponsibleSessionID {
				t.Fatalf("waiting task %+v %v", current, err)
			}
			if scenario == "review after" {
				review(wake)
				if _, err := r.service.settleInput(ctx, wake.ID, engine.Outcome{Status: "done", Answer: "Verified"}); err != nil {
					t.Fatal(err)
				}
				current, err = r.q.GetTask(ctx, task.ID)
				if err != nil || current.Status != tasksvc.StatusInReview || current.Generation != task.Generation {
					t.Fatalf("review %+v %v", current, err)
				}
				return
			}
			// Then a second drop stops the delivery.
			if _, err := r.service.settleInput(ctx, "cli-resume:"+orig.ID, engine.Outcome{Status: "unanswered", Reason: engine.CLIRunnerDropped}); err != nil {
				t.Fatal(err)
			}
			current, err = r.q.GetTask(ctx, task.ID)
			if err != nil || current.AttentionReason != "stopped" {
				t.Fatalf("failed delivery %+v %v", current, err)
			}
		})
	}
}

func TestUserChannelReplyFollowsContinuedTurn(t *testing.T) {
	for _, scenario := range []string{"sent", "failed", "unpaired", "stopped", "notify before", "notify after", "ordinary unknown"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			// Given a paired channel receipt with an outstanding reply.
			ctx := t.Context()
			r := startNative(t, "echo")
			id, call := taskParent(t, r)
			savedCLIContext(t, r, id)
			settings := sqlc.SetTelegramSettingsParams{BotID: "bot", Token: "123:fixture", AllowedUsers: "42"}
			if _, err := r.q.SetTelegramSettings(ctx, settings); err != nil {
				t.Fatal(err)
			}
			const orig = "channel"
			const wake = "cli-resume:" + orig
			if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{SessionID: id, ID: orig, Source: db.SourceUser, Origin: "telegram:42", ChannelContext: `{"accountId":"123"}`, Content: "answer", Attachments: "[]"}); err != nil {
				t.Fatal(err)
			}
			notify := func(source string) string {
				t.Helper()
				call.SourceRequestID, call.RunInputIDs = source, []string{source}
				notice, err := r.service.ToolNotifyUser(ctx, call, NotifyUserArgs{Content: "answer", Channel: "telegram"})
				if err != nil {
					t.Fatal(err)
				}
				return notice
			}
			var notice string
			if scenario == "notify before" || scenario == "ordinary unknown" {
				notice = notify(orig)
			}
			if scenario == "sent" || scenario == "failed" {
				question, err := r.service.ToolAskUser(ctx, call, AskUserArgs{Question: "Proceed?", Options: []string{"Yes", "No"}})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := r.q.AnswerQuestion(ctx, sqlc.AnswerQuestionParams{SessionID: id, BotID: "bot", ID: question.ID, SubmissionID: sql.NullString{String: orig, Valid: true}}); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "ordinary unknown" {
				if _, err := r.service.settleInput(ctx, orig, engine.Outcome{Status: "unanswered", Reason: engine.CLIUnknownOutcome}); err != nil {
					t.Fatal(err)
				}
				if msg, err := r.q.GetOutboxMessage(ctx, orig); err != nil || msg.Reason != engine.CLIUnknownOutcome {
					t.Fatalf("missing ordinary failure reply: %+v %v", msg, err)
				}
				return
			}
			// When the Runner drops, keep the pending reaction and defer delivery.
			drop := engine.Outcome{Status: "unanswered", Reason: engine.CLIRunnerDropped}
			if _, err := r.service.settleInput(ctx, orig, drop); err != nil {
				t.Fatal(err)
			}
			receipt := func() sqlc.GetChannelReactionReceiptRow {
				t.Helper()
				row, err := r.q.GetChannelReactionReceipt(ctx, sqlc.GetChannelReactionReceiptParams{ID: orig, DroppedReason: engine.CLIRunnerDropped})
				if err != nil {
					t.Fatal(err)
				}
				return row
			}
			if scenario != "notify before" && receipt().Continuing != 1 {
				t.Fatal(receipt())
			}
			event := engine.Outcome{Status: "done", AnswerID: 55, Answer: "completed"}
			switch scenario {
			case "notify after":
				notice = notify(wake)
				event = drop
			case "unpaired":
				settings.AllowedUsers = ""
				if _, err := r.q.SetTelegramSettings(ctx, settings); err != nil {
					t.Fatal(err)
				}
			case "failed":
				event = drop
			case "stopped":
				if _, err := r.service.withdraw(ctx, "bot", id, nil); err != nil {
					t.Fatal(err)
				}
			}
			// Then only the original receipt owns the final channel outcome.
			result, err := r.service.settleInput(ctx, wake, event)
			if err != nil {
				t.Fatal(err)
			}
			row := receipt()
			if row.Continuing != 0 {
				t.Fatal(row)
			}
			if notice != "" {
				if row.RequiredReplyID != notice || row.ExitAction != "notify_user" {
					t.Fatal(row)
				}
				if _, err := r.q.GetOutboxMessage(ctx, orig); !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("duplicate reply: %v", err)
				}
				return
			}
			msg, err := r.q.GetOutboxMessage(ctx, orig)
			if err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "unpaired":
				if result.outboxPeer != "" || row.ReplyStatus != "failed" {
					t.Fatal(row)
				}
			case "stopped":
				if row.Reason.String != "stopped" || msg.Reason != "stopped" {
					t.Fatal(row)
				}
			case "sent", "failed":
				question, err := r.q.GetQuestionBySource(ctx, "source")
				if err != nil {
					t.Fatal(err)
				}
				if scenario == "sent" {
					if question.Status != "consumed" || row.RequiredReplyID != orig || result.outboxPeer != "telegram:42" {
						t.Fatal(question.Status, row)
					}
					if err := r.q.MarkOutboxSent(ctx, sqlc.MarkOutboxSentParams{ID: orig, DeliveredAt: sql.NullInt64{Int64: 1, Valid: true}, RemoteIds: "[]"}); err != nil {
						t.Fatal(err)
					}
					if receipt().ReplyStatus != "sent" {
						t.Fatal(receipt())
					}
				} else if question.Status != "open" || row.Status != "unanswered" || msg.Reason != engine.CLIRunnerDropped {
					t.Fatal(question.Status, row)
				}
			}
		})
	}
}

func TestUserKeepsNewCLIContextDuringDropCleanup(t *testing.T) {
	t.Parallel()
	// Given a newer CLI input with an unconfirmed process group.
	ctx := t.Context()
	r := startNative(t, "echo")
	id, _ := taskParent(t, r)
	savedCLIContext(t, r, id)
	if _, err := r.q.SetCliProcessGroup(ctx, sqlc.SetCliProcessGroupParams{SessionID: id, NextGroup: 123}); err != nil {
		t.Fatal(err)
	}
	// When cleanup arrives for an older turn, only the matching anchor can clear the context.
	for _, anchor := range []int64{11, 12} {
		if err := r.q.ClearCliBindingIfAnchor(ctx, sqlc.ClearCliBindingIfAnchorParams{SessionID: id, SeenInput: anchor}); err != nil {
			t.Fatal(err)
		}
		b, err := r.q.GetCliBinding(ctx, id)
		if err != nil || b.ExternalID.Valid != (anchor == 11) || b.ProcessGroup != 123 {
			t.Fatalf("cleanup %d: %+v %v", anchor, b, err)
		}
	}
}

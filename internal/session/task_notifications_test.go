package session

import (
	"database/sql"
	"testing"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserDoesNotReceiveWebOrBackgroundQuestionsOnPairedChannels(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()
	convID, _ := taskParent(t, r)
	conv, err := r.q.GetSession(ctx, convID)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.q.InsertAutomationNotificationTarget(ctx, sqlc.InsertAutomationNotificationTargetParams{
		ID: "target", BotID: conv.BotID, Platform: "telegram", AccountID: "123", Peer: "telegram:42",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.SetPrimaryNotificationTarget(ctx, sqlc.SetPrimaryNotificationTargetParams{
		ID: conv.BotID, PrimaryNotificationTargetID: sql.NullString{String: "target", Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	task, err := tasksvc.New(r.conn, nil).CreateTask(ctx, tasksvc.Owner, tasksvc.OriginUser, tasksvc.CreateTaskParams{AssigneeBotID: conv.BotID, Title: "Sign-in", Status: tasksvc.StatusInProgress})
	if err != nil {
		t.Fatal(err)
	}
	delivery, err := r.q.GetSession(ctx, task.ResponsibleSessionID.Int64)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		id, kind, origin, exit, want string
		linked                       bool
	}{
		{"task-web", "message", "web", "ask_user", "", true},
		{"channel", "message", "telegram:17", "ask_user", "telegram:17", false},
		{"ordinary-question", "message", "web", "ask_user", "", false},
		{"ordinary-reply", "message", "web", "", "", true},
		// System inputs never inherit a paired reply address.
		{"child-result", "session_result", "web", "ask_user", "", true},
	}
	for _, tc := range cases {
		target := conv
		if tc.linked {
			target = delivery
		}
		producer, replyChannel, replyPeer := inboxIdentity(tc.origin)
		if tc.kind == "session_result" {
			producer, replyChannel, replyPeer = ProducerSubSession, "", ""
		}
		_, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
			ID: tc.id, SessionID: target.ID, Kind: tc.kind, Origin: tc.origin,
			Producer: producer, ReplyChannel: replyChannel, ReplyPeer: replyPeer,
			Content: "input", Attachments: "null", CreatedAt: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		if tc.linked {
			if err := tasksvc.BindInput(ctx, r.q, tc.id); err != nil {
				t.Fatal(err)
			}
		}
		sub, err := r.q.GetSubmission(ctx, tc.id)
		if err != nil {
			t.Fatal(err)
		}
		sub.ExitAction = tc.exit
		peer, err := writeOutboxOnSettle(ctx, r.q, sub, target, engine.Outcome{Status: "done", Answer: "Choose one."}, 2)
		if err != nil || peer != tc.want {
			t.Fatalf("%s: peer=%q, want %q; %v", tc.id, peer, tc.want, err)
		}
	}
	wake, err := r.q.GetUnadmittedTaskWake(ctx, delivery.ID)
	if err != nil {
		t.Fatal(err)
	}
	wake.ExitAction = "ask_user"
	if peer, err := writeOutboxOnSettle(ctx, r.q, wake, delivery, engine.Outcome{Status: "done", Answer: "Choose one."}, 2); err != nil || peer != "" {
		t.Fatalf("Task wake: peer=%q, want none; %v", peer, err)
	}
}

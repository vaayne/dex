package session

import (
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func TestUserPromptAccessRequiresDirectOwnerInputAndUnboundSession(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := startNative(t, "echo")
	main, mainCall := taskParent(t, r)
	allow := func(call engine.TaskContext) {
		t.Helper()
		if err := r.service.CheckPromptCaller(ctx, r.q, call); err != nil {
			t.Fatalf("%s denied: %v", call.SourceRequestID, err)
		}
	}
	deny := func(call engine.TaskContext) {
		t.Helper()
		if err := r.service.CheckPromptCaller(ctx, r.q, call); err == nil {
			t.Fatalf("%s allowed", call.SourceRequestID)
		}
	}
	session := func(key string) int64 {
		t.Helper()
		row, err := r.q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: "bot", ChannelKey: key, CreatedAt: time.Now().UnixMilli()})
		if err != nil {
			t.Fatal(err)
		}
		return row.ID
	}
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := r.conn.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	receipt := func(id int64, tag, source, origin string) engine.TaskContext {
		t.Helper()
		c, err := r.q.GetSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if !c.ExecutionID.Valid {
			ref, err := r.service.createExecution(ctx, id, "bot", engine.Options{
				Model: engine.ModelRef{Provider: "faux", ModelID: "echo"}, ThinkingLevel: "off",
			})
			if err != nil {
				t.Fatal(err)
			}
			c.ExecutionID.Int64 = ref.ID
		}
		if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
			ID: tag, SessionID: id, Source: source, Origin: origin, Content: "Prompt request", Attachments: "[]",
		}); err != nil {
			t.Fatal(err)
		}
		return engine.TaskContext{BotID: "bot", ConversationID: c.ExecutionID.Int64, SourceRequestID: tag}
	}

	// Given ordinary Main and Session input, both can read the library.
	allow(mainCall)
	chat := session("chat:ordinary")
	allow(receipt(chat, "owner-chat", db.SourceUser, "web"))
	allow(receipt(chat, "paired-channel", db.SourceUser, "telegram:owner"))

	// When a different input takes over the same chat, it has no Prompt access.
	for _, source := range []string{db.SourceAutomation, db.SourceEventReport, db.SourceWake, db.SourceParent, db.SourceChild, db.SourceReset} {
		deny(receipt(chat, "source-"+source, source, ""))
	}
	deny(receipt(chat, "unknown-origin", db.SourceUser, "unsupported:unknown"))
	stopped := receipt(chat, "stopped", db.SourceUser, "web")
	exec("UPDATE submissions SET stop_requested = 1 WHERE id = ?", stopped.SourceRequestID)
	deny(stopped)
	revoked := receipt(chat, "revoked", db.SourceUser, "telegram:owner")
	exec("UPDATE submissions SET channel_revoked = 1 WHERE id = ?", revoked.SourceRequestID)
	deny(revoked)
	settled := receipt(chat, "settled", db.SourceUser, "web")
	exec("UPDATE submissions SET status = 'done' WHERE id = ?", settled.SourceRequestID)
	deny(settled)

	// A direct Owner reply does not change the ownership of a special Session.
	tasks := tasksvc.New(r.conn, nil)
	task, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "bot", Title: "Scoped task", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	deny(receipt(task.ResponsibleSessionID.Int64, "owner-task", db.SourceUser, "web"))
	child := session("chat:child")
	exec("UPDATE sessions SET parent_id = ? WHERE id = ?", main, child)
	deny(receipt(child, "owner-child", db.SourceUser, "web"))
	auto := session("chat:automation")
	if err := r.q.CreateAutomation(ctx, sqlc.CreateAutomationParams{ID: "routine", BotID: "bot", Name: "Routine", Session: "new", RunnerID: "local", NotificationRoute: "none"}); err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO automation_runs (id, automation_id, status, session_id, created_at) VALUES ('run', 'routine', 'started', ?, 1)", auto)
	deny(receipt(auto, "owner-automation", db.SourceUser, "web"))
	dream := session("chat:dream")
	deny(receipt(dream, "dream-run", db.SourceDream, ""))
	deny(receipt(dream, "owner-dream", db.SourceUser, "web"))
	event := session("event:fixture")
	deny(receipt(event, "event-run", db.SourceEvent, "event"))
	deny(receipt(event, "owner-event", db.SourceUser, "web"))
	wrongBot := mainCall
	wrongBot.BotID = "another"
	deny(wrongBot)

	// Then a new direct Owner input has access again.
	allow(receipt(chat, "owner-returns", db.SourceUser, "web"))
}

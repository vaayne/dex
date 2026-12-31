package session

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

func TestUserSystemTurnDoesNotSendAnImplicitReply(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	conv, _ := taskParent(t, r)

	// Given a done System Turn (session_result) without notify_user or ask_user.
	if _, err := r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{
		ID: "sys-quiet-1", SessionID: conv, Content: "session result payload",
		Attachments: "null", Origin: "telegram:42", Source: db.SourceChild, CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.service.admit(t.Context(), taskInput(t, r, "sys-quiet-1")); err != nil {
		t.Fatal(err)
	}
	got := awaitReceipt(t, r, "sys-quiet-1")
	if got.Status != "done" {
		t.Fatalf("expected done system turn, got %+v", got)
	}
	var count int
	if err := r.conn.QueryRowContext(t.Context(), `SELECT count(*) FROM outbox_messages WHERE source_submission_id=?`, "sys-quiet-1").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("fail-quiet system turn must write 0 outbox rows, got %d", count)
	}

	// When a System Turn settles with an unhandled failure (e.g. model_error).
	if _, err := r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{
		ID: "sys-fail-1", SessionID: conv, Content: "session result payload",
		Attachments: "null", Origin: "telegram:42", Source: db.SourceChild, CreatedAt: 2,
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.service.settle(t.Context(), "sys-fail-1", engine.Outcome{Status: "unanswered", Reason: "model_error"}); err != nil {
		t.Fatal(err)
	}
	if err := r.conn.QueryRowContext(t.Context(), `SELECT count(*) FROM outbox_messages WHERE source_submission_id=?`, "sys-fail-1").Scan(&count); err != nil || count != 0 {
		t.Fatalf("background failure wrote %d outbound messages: %v", count, err)
	}
}

func TestUserNotifyUserSupersedesPendingTopic(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	conv, _ := taskParent(t, r)
	if _, err := r.q.SetTelegramSettings(t.Context(), sqlc.SetTelegramSettingsParams{ChannelID: "bot", Token: "123:fixture", AllowedUsers: "42"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{
		ID: "sys-notify-src", SessionID: conv, Content: "wake",
		Attachments: "null", Origin: "telegram:42", Source: db.SourceWake, CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	row, err := r.q.GetSession(t.Context(), conv)
	if err != nil {
		t.Fatal(err)
	}
	if !row.ExecutionID.Valid {
		// Ensure execution exists for toolCaller.
		if _, err := r.service.Send(t.Context(), "bot", MainKey, Message{ID: "seed-exec", Content: "hello"}); err != nil {
			t.Fatal(err)
		}
		if err := r.service.admit(t.Context(), taskInput(t, r, "seed-exec")); err != nil {
			t.Fatal(err)
		}
		awaitReceipt(t, r, "seed-exec")
		row, err = r.q.GetSession(t.Context(), conv)
		if err != nil {
			t.Fatal(err)
		}
	}
	call := engine.TaskContext{
		BotID: "bot", ConversationID: row.ExecutionID.Int64,
		SourceRequestID: "sys-notify-src", RunInputIDs: []string{"sys-notify-src"}, Key: "bot/101",
	}
	nonFinal := false
	firstID, err := r.service.ToolNotifyUser(t.Context(), call, NotifyUserArgs{Content: "step 1", Channel: "telegram", TopicKey: "deploy", Final: &nonFinal})
	if err != nil {
		t.Fatal(err)
	}
	call.Key = "bot/102"
	secondID, err := r.service.ToolNotifyUser(t.Context(), call, NotifyUserArgs{Content: "step 2", Channel: "telegram", TopicKey: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	firstMsg, err := r.q.GetOutboxMessage(t.Context(), firstID)
	if err != nil {
		t.Fatal(err)
	}
	secondMsg, err := r.q.GetOutboxMessage(t.Context(), secondID)
	if err != nil {
		t.Fatal(err)
	}
	if firstMsg.Status != "superseded" || secondMsg.Status != "pending" {
		t.Fatalf("expected first superseded and second pending, got %s / %s", firstMsg.Status, secondMsg.Status)
	}
	if err := r.q.MarkOutboxSent(t.Context(), sqlc.MarkOutboxSentParams{
		ID: secondID, RemoteIds: "[]", DeliveredAt: sql.NullInt64{Int64: r.service.now().UnixMilli(), Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	if ext := OutboxExtension("bot", engine.CLITools{}, OutboxTools{}); len(ext.Sections) != 0 {
		t.Fatal("delivery history must stay out of the system prompt")
	}
}

func TestUserNotifyUserDescriptionKeepsDirectReplyAndBoundaries(t *testing.T) {
	t.Parallel()
	ext := OutboxExtension("bot", engine.CLITools{}, OutboxTools{})
	if len(ext.Tools) != 1 || ext.Tools[0].Name != "notify_user" {
		t.Fatalf("outbox extension tools = %+v", ext.Tools)
	}
	description := ext.Tools[0].Description
	for _, want := range []string{
		"Use on a System Turn", "attach an Artifact", "progress (final=false)",
		"On ordinary user turns, reply directly in chat", "never for approval or Automation", "call this tool alone in its round",
	} {
		if !strings.Contains(description, want) {
			t.Errorf("notify_user description missing %q: %q", want, description)
		}
	}
	for _, unwanted := range []string{"Reply in plain text", "plain text on ordinary"} {
		if strings.Contains(description, unwanted) {
			t.Errorf("notify_user description contains removed text %q: %q", unwanted, description)
		}
	}
}

func TestUserChildReportsToParentFromSystemTurn(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	parent, source := taskParent(t, r)
	child, err := r.service.ToolSessionNew(t.Context(), source, NewArgs{Title: "Worker", Message: "init"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.service.admit(t.Context(), taskInput(t, r, turnID(source.Key))); err != nil {
		t.Fatal(err)
	}
	awaitReceipt(t, r, turnID(source.Key))

	// Child System Turn can explicitly escalate to parent via session_report (ToolReportParent).
	var childID int64
	if err := r.conn.QueryRowContext(t.Context(), `SELECT id FROM sessions WHERE parent_id = ?`, parent).Scan(&childID); err != nil {
		t.Fatal(err)
	}
	cRow, err := r.q.GetSession(t.Context(), childID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{
		ID: "child-bg-wake", SessionID: childID, Content: "bg done",
		Attachments: "null", Origin: "web", Source: db.SourceWake, CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	resultID, err := r.service.ToolReportParent(t.Context(), engine.TaskContext{
		BotID: "bot", ConversationID: cRow.ExecutionID.Int64,
		SourceRequestID: "child-bg-wake", RunInputIDs: []string{"child-bg-wake"}, Key: "bot/202",
	}, ReportParentArgs{Content: "explicit child escalation"})
	if err != nil {
		t.Fatal(err)
	}
	_ = child
	sub, err := r.q.GetSubmission(t.Context(), resultID)
	if err != nil {
		t.Fatal(err)
	}
	if sub.SessionID != parent || sub.Source != db.SourceChild || !strings.Contains(sub.Content, "explicit child escalation") {
		t.Fatalf("unexpected parent report submission: %+v", sub)
	}
}

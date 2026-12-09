package session

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
)

func TestUserReceivesRequiredUrgentAndFileNoticesDuringQuietHours(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	r.service.now = func() time.Time { return now }
	conv, call := taskParent(t, r)
	if _, err := r.q.SetTelegramSettings(ctx, sqlc.SetTelegramSettingsParams{BotID: "bot", Token: "123:fixture", AllowedUsers: "42"}); err != nil {
		t.Fatal(err)
	}
	if err := r.q.SetQuietHours(ctx, sqlc.SetQuietHoursParams{QuietHoursStart: "23:00", QuietHoursEnd: "08:00", QuietHoursTimezone: "UTC"}); err != nil {
		t.Fatal(err)
	}
	for _, src := range []struct{ id, kind, producer string }{
		{"channel-input", "message", ProducerUser}, {"file-wake", "wake", "scheduler"},
	} {
		if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
			ID: src.id, SessionID: conv, Origin: "telegram:42", Kind: src.kind, Content: src.id, Producer: src.producer,
			Attachments: "null", ChannelContext: `{"accountId":"123"}`,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := r.q.QueueOutboxFile(ctx, sqlc.QueueOutboxFileParams{
		ID: "attachment", OperationKey: "op", Name: "report.txt", MimeType: "text/plain", Body: []byte("report"),
		SubmissionID: "file-wake", BotID: "bot", ExecutionID: sql.NullInt64{Int64: call.ConversationID, Valid: true},
	}); err != nil || n != 1 {
		t.Fatalf("stage attachment: rows = %d, error = %v", n, err)
	}

	// Given an active window, send a final notice from Web and notices that cannot wait.
	for _, tc := range []struct {
		key, source string
		urgent      bool
		want        int64
	}{
		{"web-source", "source", false, now.Add(8 * time.Hour).UnixMilli()},
		{"urgent", "source", true, 0},
		{"required", "channel-input", false, 0},
		{"files", "file-wake", false, 0},
	} {
		call.Key, call.SourceRequestID, call.RunInputIDs = tc.key, tc.source, []string{tc.source}
		id, err := r.service.ToolNotifyUser(ctx, call, NotifyUserArgs{Content: tc.key, Channel: "telegram", Urgent: tc.urgent})
		if err != nil {
			t.Fatal(err)
		}
		row, err := r.q.GetOutboxMessage(ctx, id)
		if err != nil || row.DeliverAfter != tc.want {
			t.Fatalf("%s: deliverAfter = %d, want %d; error = %v", tc.key, row.DeliverAfter, tc.want, err)
		}
	}
	receipt, err := r.q.GetChannelReactionReceipt(ctx, "channel-input")
	if err != nil || receipt.RequiredReplyID != "notify:required" {
		t.Fatalf("required reply: %+v; error = %v", receipt, err)
	}
	file, err := r.q.GetOutboxMessage(ctx, "file:attachment")
	if err != nil || file.DeliverAfter != 0 || file.Status != "pending" {
		t.Fatalf("attachment: %+v; error = %v", file, err)
	}
}

func TestUserBoundAutomationCannotSendThroughAnInteractiveToolRegistration(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()
	conv, call := taskParent(t, r)
	if _, err := r.q.SetTelegramSettings(ctx, sqlc.SetTelegramSettingsParams{BotID: "bot", Token: "123:fixture", AllowedUsers: "42"}); err != nil {
		t.Fatal(err)
	}
	// The Session is Main, but the source receipt belongs to the Automation.
	call.SourceRequestID = "bound-automation"
	if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: call.SourceRequestID, SessionID: conv, Origin: "automation", Producer: ProducerScheduler,
		Kind: "message", Content: "Bound run", Attachments: "[]",
	}); err != nil {
		t.Fatal(err)
	}
	// A stale full tool registration must still reject text and attachment sends.
	for _, path := range []string{"", "report.txt"} {
		id, err := r.service.ToolNotifyUser(ctx, call, NotifyUserArgs{Content: "Do not send", Path: path, Channel: "telegram"})
		if id != "" || err == nil || !strings.Contains(err.Error(), "artifact_publish") {
			t.Fatalf("Automation send with path %q = (%q, %v), want artifact_publish hint", path, id, err)
		}
	}
}

func TestUserReceivesDistinctNotificationsFromTheSameRun(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()
	_, call := taskParent(t, r)
	// Given a default Telegram target and a paired WeChat target.
	if _, err := r.q.SetTelegramSettings(ctx, sqlc.SetTelegramSettingsParams{BotID: "bot", Token: "123:fixture", AllowedUsers: "42"}); err != nil {
		t.Fatal(err)
	}
	if err := r.q.SetWechatSettings(ctx, sqlc.SetWechatSettingsParams{BotID: "bot", WechatBotID: "wx", Owner: "owner"}); err != nil {
		t.Fatal(err)
	}
	if err := r.q.InsertAutomationNotificationTarget(ctx, sqlc.InsertAutomationNotificationTargetParams{
		ID: "tg", BotID: "bot", Platform: "telegram", AccountID: "123", Peer: "telegram:42",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.SetPrimaryNotificationTarget(ctx, sqlc.SetPrimaryNotificationTargetParams{
		ID: "bot", PrimaryNotificationTargetID: sql.NullString{String: "tg", Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	// When two tool calls in the same run select different targets.
	for _, tc := range []struct{ key, channel, peer string }{
		{"bot/101", "", "telegram:42"},
		{"bot/102", "wechat", "wechat:owner"},
	} {
		call.Key = tc.key
		args := NotifyUserArgs{Content: tc.peer, Channel: tc.channel, Final: new(false)}
		id, err := r.service.ToolNotifyUser(ctx, call, args)
		if err != nil {
			t.Fatal(err)
		}
		// Then each is stored before the source run settles. Replays keep the receipt.
		row, err := r.q.GetOutboxMessage(ctx, id)
		if err != nil || row.Peer != tc.peer || row.Body != tc.peer || row.Status != "pending" {
			t.Fatalf("notification = %+v, err = %v", row, err)
		}
		if again, err := r.service.ToolNotifyUser(ctx, call, args); err != nil || again != id {
			t.Fatalf("replay = %q, want %q: %v", again, id, err)
		}
	}
	if source, err := r.q.GetSubmission(ctx, call.SourceRequestID); err != nil || source.Status != "pending" {
		t.Fatalf("tool waited for settlement: status=%q, err=%v", source.Status, err)
	}
}

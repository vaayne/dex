package session

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
)

func TestUserMonitorsBoundsChainDepthAndAuthority(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	now := r.service.now()
	r.service.now = func() time.Time { return now }
	_, call := taskParent(t, r)
	// Rejects delay < 60s and > 7 days.
	if _, err := r.service.ToolMonitorSet(t.Context(), call, MonitorSetArgs{DelaySeconds: 30, Prompt: "too soon"}); err == nil {
		t.Fatal("expected error for delay < 60s")
	}
	if _, err := r.service.ToolMonitorSet(t.Context(), call, MonitorSetArgs{DelaySeconds: 8 * 24 * 3600, Prompt: "too far"}); err == nil {
		t.Fatal("expected error for delay > 7d")
	}

	// Enforces 32 active monitors per conversation and allows cancel + re-add.
	var firstMonitorID string
	for i := range maxActiveMonitors {
		call.Key = fmt.Sprintf("bot/t-cap-%d", i)
		info, err := r.service.ToolMonitorSet(t.Context(), call, MonitorSetArgs{DelaySeconds: 120, Prompt: fmt.Sprintf("check %d", i)})
		if err != nil {
			t.Fatalf("monitor %d failed: %v", i, err)
		}
		if i == 0 {
			firstMonitorID = info.ID
		}
		if info.ChainDepth != 0 {
			t.Fatalf("expected depth 0 from user turn, got %d", info.ChainDepth)
		}
	}
	call.Key = "bot/t-cap-overflow"
	if _, err := r.service.ToolMonitorSet(t.Context(), call, MonitorSetArgs{DelaySeconds: 120, Prompt: "overflow"}); err == nil {
		t.Fatal("expected active monitor cap error")
	}
	cancelled, err := r.service.ToolMonitorStop(t.Context(), call, firstMonitorID)
	if err != nil || cancelled.State != "cancelled" {
		t.Fatalf("cancel monitor: info=%+v err=%v", cancelled, err)
	}

	// Verify chain depth 0 -> 6 succeeds and depth 7 is rejected.
	sourceReq := call.SourceRequestID
	for depth := range maxMonitorChainDepth + 1 {
		call.Key = fmt.Sprintf("bot/t-chain-%d", depth)
		call.SourceRequestID = sourceReq
		info, err := r.service.ToolMonitorSet(t.Context(), call, MonitorSetArgs{DelaySeconds: 120, Prompt: fmt.Sprintf("depth %d", depth)})
		if err != nil {
			t.Fatalf("chain depth %d failed: %v", depth, err)
		}
		now = now.Add(121 * time.Second)
		if err := r.service.FireDueMonitors(t.Context()); err != nil {
			t.Fatal(err)
		}
		sourceReq = "monitor:" + strings.TrimPrefix(info.ID, "schedule-") + ":1"
		// Fire submission cannot call change=true bot tools.
		if err := r.service.ToolBotCaller(t.Context(), engine.TaskContext{
			BotID: "bot", ConversationID: call.ConversationID,
			SourceRequestID: sourceReq, Key: fmt.Sprintf("bot/botcheck-%d", depth),
		}, true); err == nil {
			t.Fatal("expected ToolBotCaller to reject monitor submission")
		}
	}
	call.Key = "bot/t-chain-exceeded"
	call.SourceRequestID = sourceReq
	if _, err := r.service.ToolMonitorSet(t.Context(), call, MonitorSetArgs{DelaySeconds: 120, Prompt: "depth 7"}); err == nil || !strings.Contains(err.Error(), "depth limit") {
		t.Fatalf("expected chain depth limit error, got %v", err)
	}
}

func TestUserMonitorsExpiryAndCancelHooks(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	now := r.service.now()
	r.service.now = func() time.Time { return now }
	conv, call := taskParent(t, r)
	expInfo, err := r.service.ToolMonitorSet(t.Context(), call, MonitorSetArgs{DelaySeconds: 60, Prompt: "missed check"})
	if err != nil {
		t.Fatal(err)
	}
	// Advance past 1h grace window.
	now = now.Add(2 * time.Hour)
	if err := r.service.FireDueMonitors(t.Context()); err != nil {
		t.Fatal(err)
	}
	row, err := r.q.GetMonitor(t.Context(), strings.TrimPrefix(expInfo.ID, "schedule-"))
	if err != nil {
		t.Fatal(err)
	}
	if row.State != "expired" || row.FireSubmissionID.String != "monitor:"+strings.TrimPrefix(expInfo.ID, "schedule-")+":1" {
		t.Fatalf("expected expired monitor, got %+v", row)
	}

	// Monitor cancels on Stop.
	call.Key = "bot/t-stop"
	stopMonitor, err := r.service.ToolMonitorSet(t.Context(), call, MonitorSetArgs{DelaySeconds: 300, Prompt: "stop me"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.service.cancelSession(t.Context(), "bot", conv, nil); err != nil {
		t.Fatal(err)
	}
	if row, err := r.q.GetMonitor(t.Context(), strings.TrimPrefix(stopMonitor.ID, "schedule-")); err != nil || row.State != "cancelled" {
		t.Fatalf("expected cancelled after Stop, got %+v, err=%v", row, err)
	}

	// Replaying a committed creation is safe. A new one after Stop is not.
	if replay, err := r.service.ToolMonitorSet(t.Context(), call, MonitorSetArgs{DelaySeconds: 300, Prompt: "stop me"}); err != nil || replay.ID != stopMonitor.ID || replay.State != "cancelled" {
		t.Fatalf("replayed after Stop: %+v err=%v", replay, err)
	}
	call.Key = "bot/late"
	if _, err := r.service.ToolMonitorSet(t.Context(), call, MonitorSetArgs{DelaySeconds: 300, Prompt: "too late"}); err == nil {
		t.Fatal("a stopped receipt created a new monitor")
	}
}

func TestUserClearingSessionCancelsLiveMonitor(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	conv, call := taskParent(t, r)

	clearMonitor, err := r.service.ToolMonitorSet(t.Context(), call, MonitorSetArgs{DelaySeconds: 300, Prompt: "clear me"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.service.settle(t.Context(), call.SourceRequestID, engine.Outcome{Status: "done", Answer: "scheduled"}); err != nil {
		t.Fatal(err)
	}
	call.Key = "bot/late"
	if _, err := r.service.ToolMonitorSet(t.Context(), call, MonitorSetArgs{DelaySeconds: 300, Prompt: "too late"}); err == nil {
		t.Fatal("a settled receipt created a new monitor")
	}
	if err := r.service.Clear(t.Context(), "bot", conv, "reset-monitors", "web", ""); err != nil {
		t.Fatal(err)
	}
	if row, err := r.q.GetMonitor(t.Context(), strings.TrimPrefix(clearMonitor.ID, "schedule-")); err != nil || row.State != "cancelled" {
		t.Fatalf("expected cancelled after Clear, got %+v, err=%v", row, err)
	}

}

func TestUserAutomationOutboxSkipsUnchanged(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	conv, _ := taskParent(t, r)
	if _, err := r.q.SetTelegramSettings(t.Context(), sqlc.SetTelegramSettingsParams{BotID: "bot", Token: "123:fixture", AllowedUsers: "42"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.SetPrimaryNotificationTarget(t.Context(), sqlc.SetPrimaryNotificationTargetParams{
		PrimaryNotificationTarget: sql.NullString{String: "123/telegram:42", Valid: true}, ID: "bot",
	}); err != nil {
		t.Fatal(err)
	}
	// Create automation + unchanged run + changed run.
	if _, err := r.conn.ExecContext(t.Context(), `
		INSERT INTO automations (id, bot_id, name, prompt, schedule, time_zone, session, enabled, notification_route, created_at, updated_at)
		VALUES ('auto-1', 'bot', 'HealthCheck', 'check', '{"kind":"daily","time":"09:00"}', 'UTC', 'new', 1, 'default', 1, 1)
	`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, outcome string
		wantRows    int
	}{
		{"run-unchanged", "unchanged", 0},
		{"run-changed", "changed", 1},
	} {
		if _, err := r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{
			ID: tc.id, SessionID: conv, Content: "routine", Attachments: "null", Origin: "web", Source: db.SourceUser, CreatedAt: 1,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.conn.ExecContext(t.Context(), `
			INSERT INTO automation_runs (id, automation_id, status, outcome, summary, duplicate, created_at)
			VALUES (?, 'auto-1', 'started', ?, 'summary', 0, 1)
		`, tc.id, tc.outcome); err != nil {
			t.Fatal(err)
		}
		if err := queueAutomationOutbox(t.Context(), r.q, tc.id, conv, r.service.now().UnixMilli(), nil, nil); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := r.conn.QueryRowContext(t.Context(), `SELECT count(*) FROM outbox_messages WHERE id = ?`, "automation:"+tc.id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != tc.wantRows {
			t.Fatalf("outcome %s: want %d outbox rows, got %d", tc.outcome, tc.wantRows, n)
		}
	}
}

func TestUserAutomationNoticeCarriesTheFinalAnswer(t *testing.T) {
	t.Parallel()
	// Given a Telegram target and a changed Automation run.
	r := startNative(t, "echo")
	conv, _ := taskParent(t, r)
	if _, err := r.q.SetTelegramSettings(t.Context(), sqlc.SetTelegramSettingsParams{BotID: "bot", Token: "123:fixture", AllowedUsers: "42"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.SetPrimaryNotificationTarget(t.Context(), sqlc.SetPrimaryNotificationTargetParams{
		PrimaryNotificationTarget: sql.NullString{String: "123/telegram:42", Valid: true}, ID: "bot",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.ExecContext(t.Context(), `
		INSERT INTO automations (id, bot_id, name, prompt, schedule, time_zone, session, enabled, notification_route, created_at, updated_at)
		VALUES ('auto-1', 'bot', 'HealthCheck', 'check', '{"kind":"daily","time":"09:00"}', 'UTC', 'new', 1, 'default', 1, 1)
	`); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("full answer line\n", 600) + "end of answer"
	for _, tc := range []struct {
		id, answer, summary, reason, want string
	}{
		{"run-answer", "  " + long + "\n", "short summary", "", "HealthCheck: changed\n" + long},
		{"run-summary", " \n", "short summary", "", "HealthCheck: changed\nshort summary"},
		{"run-reason", "", "", "no summary", "HealthCheck: changed\nno summary"},
	} {
		if _, err := r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{
			ID: tc.id, SessionID: conv, Content: "routine", Attachments: "null", Origin: "web", Source: db.SourceUser, CreatedAt: 1,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.conn.ExecContext(t.Context(), `UPDATE submissions SET answer = ? WHERE id = ?`, tc.answer, tc.id); err != nil {
			t.Fatal(err)
		}
		if _, err := r.conn.ExecContext(t.Context(), `
			INSERT INTO automation_runs (id, automation_id, status, outcome, summary, reason, duplicate, created_at)
			VALUES (?, 'auto-1', 'started', 'changed', ?, NULLIF(?, ''), 0, 1)
		`, tc.id, tc.summary, tc.reason); err != nil {
			t.Fatal(err)
		}

		// When the run queues its notice.
		if err := queueAutomationOutbox(t.Context(), r.q, tc.id, conv, r.service.now().UnixMilli(), nil, nil); err != nil {
			t.Fatal(err)
		}

		// Then the notice has the whole final answer, or the summary, or the reason, in that order.
		var body string
		if err := r.conn.QueryRowContext(t.Context(), `SELECT body FROM outbox_messages WHERE id = ?`, "automation:"+tc.id).Scan(&body); err != nil {
			t.Fatal(err)
		}
		if body != tc.want {
			t.Fatalf("%s: body has %d bytes, want %d: %.80q", tc.id, len(body), len(tc.want), body)
		}
	}
}

func TestUserSourceMonitorReplayKeepsTheOriginalDeadlineAndOwner(t *testing.T) {
	t.Parallel()
	// Given a committed trusted Source condition in a writable Session.
	r := startNative(t, "echo")
	_, call := taskParent(t, r)
	now := r.service.now()
	r.service.now = func() time.Time { return now }
	args := MonitorSetArgs{Event: &EventMonitorArgs{Namespace: "fixture", ObjectType: "issue", ObjectKey: "1", EventType: "closed", Revision: "v1", DeadlineAt: now.Add(time.Minute).UnixMilli()}}
	info, err := r.service.ToolMonitorSet(t.Context(), call, args)
	if err != nil {
		t.Fatal(err)
	}
	// When its deadline has passed, replay returns the expired record, not a new wait.
	now = now.Add(2 * time.Minute)
	if err := r.service.FireDueMonitors(t.Context()); err != nil {
		t.Fatal(err)
	}
	if replay, err := r.service.ToolMonitorSet(t.Context(), call, args); err != nil || replay.ID != info.ID || replay.State != "expired" {
		t.Fatalf("replay=%+v err=%v", replay, err)
	}
	// A reminder cannot take over the committed key.
	if _, err := r.service.ToolMonitorSet(t.Context(), call, MonitorSetArgs{DelaySeconds: 60, Prompt: "other"}); err == nil {
		t.Fatal("reused event key as a reminder")
	}
}

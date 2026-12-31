package notify_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/notify"
)

func TestUserQuietHoursValidation(t *testing.T) {
	t.Parallel()
	for _, cfg := range []notify.QuietHours{
		{}, {Start: "00:00", End: "23:59", Timezone: "UTC"},
	} {
		if err := notify.ValidateQuietHours(cfg); err != nil {
			t.Errorf("valid config %+v: %v", cfg, err)
		}
	}
	for _, cfg := range []notify.QuietHours{
		{Start: "01:00", Timezone: "UTC"}, {End: "01:00", Timezone: "UTC"},
		{Start: "1:00", End: "08:00", Timezone: "UTC"}, {Start: "24:00", End: "08:00", Timezone: "UTC"},
		{Start: "01:00", End: "08:60", Timezone: "UTC"}, {Start: "08:00", End: "08:00", Timezone: "UTC"},
		{Start: "01:00", End: "08:00"}, {Start: "01:00", End: "08:00", Timezone: "Local"},
		{Start: "01:00", End: "08:00", Timezone: "Invalid/Zone"},
	} {
		if err := notify.ValidateQuietHours(cfg); err == nil {
			t.Errorf("accepted invalid config %+v", cfg)
		}
	}
}

func TestUserQuietHoursEndInLocalTime(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, start, end, zone, now, want string
	}{
		{"disabled", "", "", "", "2026-11-30T01:00:00Z", ""},
		{"before start", "01:00", "07:00", "UTC", "2026-11-30T00:59:59Z", ""},
		{"at start", "01:00", "07:00", "UTC", "2026-11-30T01:00:00Z", "2026-11-30T07:00:00Z"},
		{"at end", "01:00", "07:00", "UTC", "2026-11-30T07:00:00Z", ""},
		{"before midnight", "23:00", "08:00", "Asia/Tokyo", "2026-11-30T14:00:00Z", "2026-11-30T23:00:00Z"},
		{"after midnight", "23:00", "08:00", "Asia/Tokyo", "2026-11-30T19:00:00Z", "2026-11-30T23:00:00Z"},
		{"spring clock change", "23:00", "08:00", "America/New_York", "2026-03-08T04:00:00Z", "2026-03-08T12:00:00Z"},
		{"end skipped by clock change", "01:00", "02:30", "America/New_York", "2026-03-08T06:30:00Z", "2026-03-08T07:00:00Z"},
		{"end repeated by clock change", "00:00", "01:30", "America/New_York", "2026-11-01T06:15:00Z", "2026-11-01T06:30:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			parse := func(raw string) time.Time {
				t.Helper()
				v, err := time.Parse(time.RFC3339, raw)
				if err != nil {
					t.Fatal(err)
				}
				return v
			}
			var want int64
			if tc.want != "" {
				want = parse(tc.want).UnixMilli()
			}
			got, ok := notify.NextQuietHoursEnd(parse(tc.now), notify.QuietHours{Start: tc.start, End: tc.end, Timezone: tc.zone})
			if got != want || ok != (tc.want != "") {
				t.Fatalf("end = (%d, %v), want (%d, %v)", got, ok, want, tc.want != "")
			}
		})
	}
}

func TestUserNotificationEnqueueIsAtomicAndReplaySafe(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.ExecContext(ctx, `INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('bot', 'Bot', '', '', 1);
INSERT INTO sessions (id, bot_id, channel_key, created_at) VALUES (1, 'bot', 'main', 1);
INSERT INTO channels(id,platform,target_session_id) VALUES ('bot','telegram',1);
INSERT INTO telegram_settings (channel_id, token, allowed_users) VALUES ('bot', '123:fixture', '42,43');
INSERT INTO submissions (id, session_id, content, status, origin, created_at) VALUES ('source', 1, '', 'done', 'web', 1);`); err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(conn)
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	msg := notify.Message{
		ID: "alert", EventID: "event", BotID: "bot", ChannelID: "bot", SessionID: 1,
		Kind: "automation", Peer: "telegram:42", ChannelContext: `{"channelId":"bot","targetId":1,"bindingVersion":1,"accountId":"123"}`,
		TopicKey: "topic", Now: now, Deferrable: true, AllowSupersede: true,
		SourceSubmissionID: sql.NullString{String: "source", Valid: true},
	}
	enqueue := func(q *sqlc.Queries, msg notify.Message, want notify.Result) {
		t.Helper()
		if got, err := notify.EnqueueInTx(ctx, q, msg); err != nil || got != want {
			t.Fatalf("enqueue = (%+v, %v), want %+v", got, err, want)
		}
	}

	// Given the settings and notification are written in the same transaction.
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	inTx := q.WithTx(tx)
	if err := inTx.SetQuietHours(ctx, sqlc.SetQuietHoursParams{QuietHoursStart: "23:00", QuietHoursEnd: "08:00", QuietHoursTimezone: "UTC"}); err != nil {
		t.Fatal(err)
	}
	enqueue(inTx, msg, notify.Result{ID: "alert", Inserted: true})
	reply := msg
	reply.ID, reply.EventID, reply.Kind, reply.TopicKey = "reply", "reply-event", "reply", ""
	reply.Deferrable = false
	enqueue(inTx, reply, notify.Result{ID: "reply", Inserted: true})
	notice := msg
	notice.ID, notice.EventID, notice.Kind, notice.TopicKey = "notice", "notice-event", "proactive", ""
	notice.WriteWeb = true
	enqueue(inTx, notice, notify.Result{ID: "notice", Inserted: true})
	// When a replay supplies a different ID and target, it gets the first receipt.
	replay := msg
	replay.ID = "replacement"
	enqueue(inTx, replay, notify.Result{ID: "alert", Replayed: true})
	replay.Peer = "telegram:43"
	enqueue(inTx, replay, notify.Result{ID: "alert", Replayed: true})

	// Then the original remains pending. The Web copy and the reply are immediate.
	for id, want := range map[string]int64{"alert": now.Add(8 * time.Hour).UnixMilli(), "notice": now.Add(8 * time.Hour).UnixMilli(), "reply": 0} {
		row, err := inTx.GetOutboxMessage(ctx, id)
		if err != nil || row.Status != "pending" || row.DeliverAfter != want {
			t.Fatalf("outbox %s: status = %s, deliverAfter = %d, error = %v", id, row.Status, row.DeliverAfter, err)
		}
	}
	pending, err := inTx.ListPendingOutboxMessages(ctx, sqlc.ListPendingOutboxMessagesParams{
		ChannelID: "bot", Channel: sql.NullString{String: "telegram", Valid: true}, Now: now.Add(8 * time.Hour).UnixMilli(),
	})
	if err != nil || len(pending) != 3 || pending[0].ID != "alert" {
		t.Fatalf("sendable messages = %+v, error = %v", pending, err)
	}
	web, err := inTx.ListTimelineNotifications(ctx, sqlc.ListTimelineNotificationsParams{BotID: "bot", SessionID: 1, PageSize: 10})
	if err != nil || len(web) != 1 || web[0].ID != "web:notice" || web[0].CreatedAt != now.UnixMilli() {
		t.Fatalf("Web notices = %+v, error = %v", web, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	// A canceled transaction leaves no receipt in either destination.
	rollback, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rollback.Rollback() }()
	notice.ID, notice.EventID = "canceled", "canceled-event"
	enqueue(q.WithTx(rollback), notice, notify.Result{ID: "canceled", Inserted: true})
	if err := rollback.Rollback(); err != nil {
		t.Fatal(err)
	}
	if id, err := q.FindNotificationReceipt(ctx, notice.EventID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("rolled-back receipt = %q, error = %v", id, err)
	}
}

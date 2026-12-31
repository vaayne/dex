package session

import (
	"errors"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/dbtest"
)

func submissionCount(t *testing.T, r *nativeTest) int {
	t.Helper()
	var n int
	if err := r.conn.QueryRowContext(t.Context(), "SELECT count(*) FROM submissions").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A callback that was already running when the owner deleted the bot must not start new work.
func TestUserDeletedBotRejectsLateChannelInput(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	main, err := r.service.Main(t.Context(), "bot")
	if err != nil {
		t.Fatal(err)
	}
	if err := dbtest.DeleteBot(t.Context(), r.conn, "bot"); err != nil {
		t.Fatal(err)
	}
	for _, origin := range []string{"telegram:42", "feishu:owner", "wechat:owner"} {
		id := testChannelID("bot", origin)
		err := r.service.SubmitMessage(t.Context(), id, origin, "late-"+origin, Message{Content: "late input", ChannelContext: ChannelContext{ChannelID: id, TargetID: main.ID}})
		if !errors.Is(err, ErrChannelUnauthorized) {
			t.Fatalf("%s: err = %v, want ErrChannelUnauthorized", origin, err)
		}
	}
	if n := submissionCount(t, r); n != 0 {
		t.Fatalf("%d submissions exist for an deleted bot", n)
	}
}

// The scheduler can hold a snapshot after the owner removes the routine and then the bot.
func TestUserDeletedBotRejectsSchedulerSnapshot(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	now := time.Now().UnixMilli()
	if _, err := r.conn.ExecContext(t.Context(), `INSERT INTO automations(id,bot_id,name,prompt,schedule,time_zone,session,enabled,next_due_at,created_at,updated_at) VALUES('auto','bot','Check','late scheduled input','{"kind":"once","at":1}','UTC','new',1,1,?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	key := sqlc.GetAutomationParams{ID: "auto", BotID: "bot"}
	snapshot, err := r.q.GetAutomation(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	if err := dbtest.DeleteBot(t.Context(), r.conn, "bot"); !errors.Is(err, db.ErrBotBusy) {
		t.Fatalf("err = %v, want ErrBotBusy", err)
	}
	if _, err := r.q.GetBot(t.Context(), snapshot.BotID); err != nil {
		t.Fatalf("bot missing after blocked deletion: %v", err)
	}
	if got, err := r.q.GetAutomation(t.Context(), key); err != nil || got != snapshot {
		t.Fatalf("automation changed after blocked deletion: got %+v, want %+v, err=%v", got, snapshot, err)
	}
	if err := r.q.DeleteAutomation(t.Context(), sqlc.DeleteAutomationParams{ID: snapshot.ID, BotID: snapshot.BotID}); err != nil {
		t.Fatal(err)
	}
	if err := dbtest.DeleteBot(t.Context(), r.conn, "bot"); err != nil {
		t.Fatal(err)
	}
	result, err := r.service.EnqueueAutomation(t.Context(), AutomationInput{Expected: snapshot,
		Run: sqlc.CreateAutomationRunParams{ID: "run", AutomationID: snapshot.ID, Status: "started", DueAt: snapshot.NextDueAt, CreatedAt: now}})
	if !errors.Is(err, db.ErrBotMissing) || result.Created {
		t.Fatalf("created=%v err=%v, want ErrBotMissing", result.Created, err)
	}
	var runs int
	if err := r.conn.QueryRowContext(t.Context(), "SELECT count(*) FROM automation_runs").Scan(&runs); err != nil || runs != 0 || submissionCount(t, r) != 0 {
		t.Fatalf("runs=%d submissions=%d err=%v", runs, submissionCount(t, r), err)
	}
}

// Accept the input without a running reconciler so it stays pending during deletion.
func TestUserInputBeforeDeleteMakesTheBotBusy(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	if err := testAcceptMessage(t.Context(), r.service, "telegram:42", "first", Message{Content: "hello"}); err != nil {
		t.Fatal(err)
	}
	if err := dbtest.DeleteBot(t.Context(), r.conn, "bot"); !errors.Is(err, db.ErrBotBusy) {
		t.Fatalf("err = %v, want ErrBotBusy", err)
	}
}

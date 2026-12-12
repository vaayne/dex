package session

import (
	"errors"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/dbtest"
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
	if err := dbtest.DeleteBot(t.Context(), r.conn, "bot"); err != nil {
		t.Fatal(err)
	}
	for _, origin := range []string{"telegram:42", "feishu:owner", "wechat:owner"} {
		err := r.service.SubmitMessage(t.Context(), "bot", origin, "late-"+origin, Message{Content: "late input"})
		if !errors.Is(err, db.ErrBotMissing) {
			t.Fatalf("%s: err = %v, want ErrBotMissing", origin, err)
		}
	}
	if n := submissionCount(t, r); n != 0 {
		t.Fatalf("%d submissions exist for an deleted bot", n)
	}
}

// The scheduler read a due routine, then the owner deleted the idle bot. The routine did not
// change, so the snapshot check passes; the deletion check must stop the run.
func TestUserDeletedBotRejectsSchedulerSnapshot(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	now := time.Now().UnixMilli()
	if _, err := r.conn.ExecContext(t.Context(), `INSERT INTO automations(id,bot_id,name,prompt,schedule,time_zone,session,enabled,next_due_at,created_at,updated_at) VALUES('auto','bot','Check','late scheduled input','{"kind":"once","at":1}','UTC','new',1,1,?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	snapshot, err := r.q.GetAutomation(t.Context(), sqlc.GetAutomationParams{ID: "auto", BotID: "bot"})
	if err != nil {
		t.Fatal(err)
	}
	if err := dbtest.DeleteBot(t.Context(), r.conn, "bot"); err != nil {
		t.Fatal(err)
	}
	result, err := r.service.EnqueueAutomation(t.Context(), AutomationInput{Expected: &snapshot, BotID: "bot", ChannelKey: "automation:auto:run", Content: snapshot.Prompt,
		Run: sqlc.CreateAutomationRunParams{ID: "run", AutomationID: snapshot.ID, Status: "started", DueAt: snapshot.NextDueAt, CreatedAt: now}})
	if !errors.Is(err, db.ErrBotMissing) || result.Created {
		t.Fatalf("created=%v err=%v, want ErrBotMissing", result.Created, err)
	}
	var runs int
	if err := r.conn.QueryRowContext(t.Context(), "SELECT count(*) FROM automation_runs").Scan(&runs); err != nil || runs != 0 || submissionCount(t, r) != 0 {
		t.Fatalf("runs=%d submissions=%d err=%v", runs, submissionCount(t, r), err)
	}
}

// Input first orders the deletion after it: the bot is busy. The deletion then fails.
func TestUserInputBeforeDeleteMakesTheBotBusy(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	if err := r.service.SubmitMessage(t.Context(), "bot", "telegram:42", "first", Message{Content: "hello"}); err != nil {
		t.Fatal(err)
	}
	if err := dbtest.DeleteBot(t.Context(), r.conn, "bot"); !errors.Is(err, db.ErrBotBusy) {
		t.Fatalf("err = %v, want ErrBotBusy", err)
	}
}

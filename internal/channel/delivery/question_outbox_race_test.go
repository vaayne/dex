package delivery

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
)

func pendingQuestionFixture(t *testing.T, rendered string) (*Manager, *sql.DB) {
	t.Helper()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	manager := New(ctx, conn, nil, "fixture-bot", nil, nil, nil)
	t.Cleanup(manager.Close)
	if _, err := conn.ExecContext(ctx, `
INSERT INTO bots (id,name,model_provider,model_id,created_at) VALUES ('fixture-bot','Fixture','','',1);
INSERT INTO telegram_settings (bot_id,token,allowed_users) VALUES ('fixture-bot','123:fixture','42');
INSERT INTO sessions (id,bot_id,channel_key,title,created_at) VALUES (1,'fixture-bot','main','Main',1),(2,'fixture-bot','session:child','Child',1);
UPDATE sessions SET parent_id=1 WHERE id=2;
INSERT INTO submissions (id,session_id,content,status,source_key,origin,source,channel_context,created_at) VALUES
    ('original',1,'Delegate','done','original-key','telegram:42','user','{"accountId":"123","senderId":"42"}',1),
    ('child-turn',2,'Ask user','done',NULL,'','parent','{}',2);
UPDATE submissions SET parent_request_id='original' WHERE id='child-turn';
INSERT INTO questions (id,bot_id,session_id,source_submission_id,tool_operation_key,text,options_json,status,created_at)
VALUES ('q-1','fixture-bot',2,'child-turn','op-1','Proceed?','["Yes","No"]','open',2);
INSERT INTO outbox_messages (id,event_id,bot_id,session_id,source_submission_id,kind,peer,channel_context,body,rendered_message,status,created_at)
VALUES ('question:q-1','question:q-1','fixture-bot',2,'child-turn','question','telegram:42','{"accountId":"123","senderId":"42"}','[Child] Proceed?',?, 'pending',3);`, rendered); err != nil {
		t.Fatal(err)
	}
	return manager, conn
}

func TestUserAnsweredQuestionNeverSendsAfterRenderNewRace(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	// Given an unfrozen pending question outbox row whose question is still open when flush loads it.
	manager, conn := pendingQuestionFixture(t, "")
	q := sqlc.New(conn)
	raced := false
	// When the question is answered after renderNew reads it and before FreezeQuestionOutboxMessage commits.
	bot := &revokeBeforeSendBot{beforeSend: func() {
		raced = true
		if _, err := q.AnswerQuestion(ctx, sqlc.AnswerQuestionParams{
			ID:           "q-1",
			BotID:        "fixture-bot",
			SessionID:    2,
			SubmissionID: sql.NullString{String: "answer-1", Valid: true},
		}); err != nil {
			t.Fatal(err)
		}
	}}
	if _, err := manager.flush(ctx, "telegram", &runtime{bot: bot}); err != nil {
		t.Fatal(err)
	}
	// Then FreezeQuestionOutboxMessage affects 0 rows, the outbox row is superseded, and nothing is sent.
	var status string
	if err := conn.QueryRowContext(ctx, `SELECT status FROM outbox_messages WHERE id = 'question:q-1'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if !raced || bot.sends != 0 || status != "superseded" {
		t.Fatalf("raced=%t sends=%d status=%q, want raced=true sends=0 status=superseded", raced, bot.sends, status)
	}
}

func TestUserFrozenQuestionOutboxSupersedesIfClosedBeforeSend(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	// Given an already frozen pending question outbox row whose question was answered before retry/send.
	manager, conn := pendingQuestionFixture(t, `{"Text":"[Child] Proceed?"}`)
	if _, err := conn.ExecContext(ctx, `UPDATE questions SET status = 'answered' WHERE id = 'q-1'`); err != nil {
		t.Fatal(err)
	}
	bot := &revokeBeforeSendBot{}
	// When flush processes the frozen question row.
	if _, err := manager.flush(ctx, "telegram", &runtime{bot: bot}); err != nil {
		t.Fatal(err)
	}
	// Then the outbox row is superseded and never sent.
	var status string
	if err := conn.QueryRowContext(ctx, `SELECT status FROM outbox_messages WHERE id = 'question:q-1'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if bot.sends != 0 || status != "superseded" {
		t.Fatalf("sends=%d status=%q, want sends=0 status=superseded", bot.sends, status)
	}
}

package delivery

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserClosedQuestionOutboxSupersedesWithoutSending(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		rendered string
		preClose bool
	}{
		{name: "answered_during_render", rendered: ""},
		{name: "closed_after_freeze", rendered: `{"Text":"[Child] Proceed?"}`, preClose: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			// Given a pending question outbox row (either unfrozen or already frozen for retry).
			conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			manager := New(ctx, conn, nil, "fixture-bot", nil, nil, nil)
			t.Cleanup(manager.Close)
			if _, err := conn.ExecContext(ctx, `
INSERT INTO bots (id,name,model_provider,model_id,created_at) VALUES ('fixture-bot','Fixture','','',1);
INSERT INTO sessions (id,bot_id,channel_key,title,created_at) VALUES (1,'fixture-bot','main','Main',1),(2,'fixture-bot','session:child','Child',1);
INSERT INTO channels(id,platform,target_session_id) VALUES ('fixture-bot','telegram',1);
INSERT INTO telegram_settings (channel_id,token,allowed_users) VALUES ('fixture-bot','123:fixture','42');
UPDATE sessions SET parent_id=1 WHERE id=2;
INSERT INTO submissions (id,session_id,content,status,source_key,origin,source,channel_context,created_at) VALUES
    ('original',1,'Delegate','done','original-key','telegram:42','user','{"channelId":"fixture-bot","targetId":1,"bindingVersion":1,"accountId":"123","senderId":"42"}',1),
    ('child-turn',2,'Ask user','done',NULL,'','parent','{}',2);
UPDATE submissions SET parent_request_id='original' WHERE id='child-turn';
INSERT INTO questions (id,bot_id,session_id,source_submission_id,tool_operation_key,text,options_json,status,created_at)
VALUES ('q-1','fixture-bot',2,'child-turn','op-1','Proceed?','["Yes","No"]','open',2);
INSERT INTO outbox_messages (id,event_id,bot_id,channel_id,session_id,source_submission_id,kind,peer,channel_context,body,rendered_message,status,created_at)
VALUES ('question:q-1','question:q-1','fixture-bot','fixture-bot',2,'child-turn','question','telegram:42','{"channelId":"fixture-bot","targetId":1,"bindingVersion":1,"accountId":"123","senderId":"42"}','[Child] Proceed?',?, 'pending',3);`, tc.rendered); err != nil {
				t.Fatal(err)
			}

			// When the question is closed before or during renderNew, flush must supersede without sending.
			q := sqlc.New(conn)
			closeQ := func() {
				if _, err := q.AnswerQuestion(ctx, sqlc.AnswerQuestionParams{
					ID: "q-1", BotID: "fixture-bot", SessionID: 2,
					SubmissionID: sql.NullString{String: "answer-1", Valid: true},
				}); err != nil {
					t.Fatal(err)
				}
			}
			bot := &revokeBeforeSendBot{}
			raced := tc.preClose
			if tc.preClose {
				closeQ()
			} else {
				bot.beforeSend = func() { raced = true; closeQ() }
			}
			if _, err := manager.flush(ctx, "telegram", &runtime{bot: bot}); err != nil {
				t.Fatal(err)
			}

			// Then the outbox row is superseded and nothing is sent to Telegram.
			var status string
			if err := conn.QueryRowContext(ctx, `SELECT status FROM outbox_messages WHERE id = 'question:q-1'`).Scan(&status); err != nil {
				t.Fatal(err)
			}
			if !raced || bot.sends != 0 || status != "superseded" {
				t.Fatalf("raced=%t sends=%d status=%q, want raced=true sends=0 status=superseded", raced, bot.sends, status)
			}
		})
	}
}

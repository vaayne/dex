package app_test

import (
	"crypto/sha256"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
)

func TestUserUpgradesConfiguredChannels(t *testing.T) {
	t.Parallel()
	for _, layout := range []string{"split", "unified"} {
		t.Run(layout, func(t *testing.T) {
			// Given a populated installation with the same Bot on three different platforms.
			ctx := t.Context()
			tg, fs, wx := newFakeTelegram(t), newFakeFeishu(t), newFakeWechat(t)
			wx.batch("cursor", wxText(42, "owner", "already processed"))
			cfg := app.Config{DataDir: t.TempDir(), Home: t.TempDir(), ToolEnv: map[string]string{"PATH": "/usr/bin:/bin"}, FakeModel: true, TelegramAPIURL: tg.srv.URL, FeishuAPIURL: fs.server.URL, WechatAPIURL: wx.srv.URL, WechatHTTPClient: wx.srv.Client(), Version: "test"}
			path := filepath.Join(cfg.DataDir, "control.sqlite")
			old, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = old.Close() })
			p, err := goose.NewProvider(goose.DialectSQLite3, old, os.DirFS("../db/migrations"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = p.UpTo(ctx, 20261230150000); err != nil {
				t.Fatal(err)
			}
			if layout == "unified" {
				if _, err = p.ApplyVersion(ctx, 20261231100000, true); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = old.ExecContext(ctx, `
INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES('default','Dex','faux','echo',1),('late','Late','faux','echo',1);
INSERT INTO sessions(id,bot_id,channel_key,created_at) VALUES(7,'default','main',1),(35,'late','chat:old',1);
DELETE FROM sessions WHERE id=35;
INSERT INTO telegram_settings(bot_id,token,allowed_users,webhook_url,webhook_secret) VALUES('default','123:secret','42','https://hooks.example.test/hooks/channels/telegram/default','fixture-secret');
INSERT INTO feishu_settings(bot_id,app_id,app_secret,brand,owner_id,verification_token) VALUES('default','app','fixture','feishu','owner','verify-me');
INSERT INTO wechat_settings VALUES('default','wechat-secret',?,'bot1','owner');
INSERT INTO wechat_runtime VALUES('bot1','owner','cursor','context','00000000000000000042',0);
INSERT INTO telegram_album_members(source_key,bot_id,account_id,sender_id,peer,group_key,input_json,received_at,state)
VALUES ('telegram:123:5','default','123','42','telegram:42','album','{}',1,'transferred');
INSERT INTO telegram_effects(operation_key,bot_id,account_id,sender_id,peer,source_key,kind,input_json,state,created_at)
VALUES ('stt:telegram:123:6','default','123','42','telegram:42','telegram:123:6','stt','{"ChannelContext":{"accountId":"123","senderId":"42"}}','done',1);
INSERT INTO telegram_managed_setups(id,bot_id,manager_id,username,expires_at) VALUES('setup','late',1,'pending',4102444800000);
UPDATE bots SET primary_notification_target='123/telegram:42' WHERE id='default';
INSERT INTO submissions(id,session_id,source_key,origin,source,channel_context,content,status,created_at)
VALUES ('input',7,'telegram:123:9','telegram:42','user','{"accountId":"123","senderId":"42"}','previous','done',1);
INSERT INTO submissions(id,session_id,source_key,origin,source,channel_context,content,status,created_at,channel_revoked)
VALUES ('revoked',7,'telegram:123:8','telegram:42','user','{"accountId":"123","senderId":"42"}','revoked','done',1,1);
INSERT INTO channel_commands(bot_id,source_key,peer,channel_key,command,answer,completed,delivered_at,channel_context)
VALUES ('default','feishu:app:old','feishu:owner','main','/help','ok',1,1,'{"accountId":"app"}');
INSERT INTO channel_webhook_queue(platform,account,event_id,bot_id,received_at,payload) VALUES('telegram','123','9','default',4102444800000,NULL);
INSERT INTO questions(id,bot_id,session_id,source_submission_id,tool_operation_key,text,options_json,status,created_at)
VALUES('question','default',7,'input','ask','Proceed?','["Yes","No"]','open',1);
INSERT INTO question_messages VALUES('default','telegram:42','55','question');
INSERT INTO telegram_callbacks(id,bot_id,source_id,ordinal,peer,channel_context,session_id,execution_id,context_revision,label,object_id,action,message_id,expires_at,consumed_at)
VALUES('used','default','input',0,'telegram:42','{"accountId":"123","senderId":"42"}',7,0,'','Yes','question','/answer question 0','55',4102444800000,1);
INSERT INTO outbox_messages(id,event_id,bot_id,session_id,kind,peer,channel_context,body,created_at,deliver_after)
VALUES ('later','later','default',7,'file','telegram:42','{"accountId":"123"}','note',1,4102444800000),
 ('notice','notice','default',7,'proactive','feishu:owner','{"accountId":"app"}','pending notice',1,0);
UPDATE outbox_messages SET rendered_message='{"text":"pending notice"}', body='do not re-render' WHERE id='notice';
INSERT INTO outbox_files(id,bot_id,operation_key,outbox_id,name,mime_type,body) VALUES('file','default','file-key','later','note','text/plain',x'6162');
`, wx.srv.URL); err != nil {
				t.Fatal(err)
			}
			// Fail after transport rows have been copied. The next startup must
			// still see the original schema, credentials and attachment bytes.
			if layout == "unified" {
				if _, err = old.ExecContext(ctx, `CREATE TRIGGER interrupt_import BEFORE UPDATE OF channel_context ON submissions
BEGIN SELECT RAISE(ABORT,'interrupted channel import'); END`); err != nil {
					t.Fatal(err)
				}
				a, startErr := app.Start(ctx, cfg)
				if startErr == nil {
					_ = a.Close()
					t.Fatal("import unexpectedly succeeded")
				}
				if !strings.Contains(startErr.Error(), "interrupted channel import") || count(t, old, `SELECT count(*) FROM telegram_settings WHERE bot_id='default' AND allowed_users='42'`) != 1 || count(t, old, `SELECT count(*) FROM outbox_files WHERE body=x'6162'`) != 1 {
					t.Fatal(startErr)
				}
				if _, err = old.ExecContext(ctx, "DROP TRIGGER interrupt_import"); err != nil {
					t.Fatal(err)
				}
			}
			if err = old.Close(); err != nil {
				t.Fatal(err)
			}
			// When normal startup upgrades the installation and resumes the pending delivery.
			d := startDexWith(t, cfg)
			tg.nextEvent(t, "setWebhook")
			fs.waitReply(t, "pending notice")
			var list []api.ChannelBinding
			d.must(t, "GET", "/api/channels", nil, &list)
			if len(list) != 4 {
				t.Fatalf("bindings: %+v", list)
			}
			first := sessionDB(t, d)
			eventually(t, "frozen notice delivered", func() (bool, any) {
				n := count(t, first, "SELECT count(*) FROM outbox_messages WHERE id='notice' AND status='sent'")
				return n == 1, n
			})
			if err := first.Close(); err != nil {
				t.Fatal(err)
			}
			d.stop()
			backups, err := filepath.Glob(filepath.Join(cfg.DataDir, "execution-backup-*", "control.sqlite"))
			if err != nil || len(backups) == 0 {
				t.Fatal("missing startup snapshot", err)
			}
			d = startDexWith(t, cfg)
			tg.nextEvent(t, "setWebhook")
			conn := sessionDB(t, d)
			// Then the same IDs, paired destinations, receipts and pending file survive restart.
			for _, b := range list {
				if b.Id == b.Target.Id || b.Version != 1 || count(t, conn, "SELECT count(*) FROM channel_destinations WHERE id=? AND bot_id=? AND (target_session_id=7 OR target_session_id>35)", b.Id, b.Target.Id) != 1 {
					t.Fatal(b)
				}
			}
			for _, query := range []string{
				"SELECT count(*) FROM bots WHERE primary_notification_target='123/telegram:42'",
				"SELECT count(*) FROM wechat_runtime WHERE cursor='cursor' AND context_token='context'",
				"SELECT count(*) FROM outbox_messages WHERE id='notice' AND status='sent' AND rendered_message->>'text'='pending notice'",
				"SELECT count(*) FROM submissions WHERE id='revoked' AND channel_revoked=1",
				"SELECT count(*) FROM telegram_album_members WHERE state='transferred' AND input_json='{}'",
				"SELECT count(*) FROM telegram_effects WHERE state='done' AND input_json->'ChannelContext'->>'channelId'=channel_id AND input_json->'ChannelContext'->>'senderId'='42'",
				"SELECT count(*) FROM outbox_files f JOIN outbox_messages o ON f.outbox_id=o.id WHERE o.status='pending' AND f.body=x'6162' AND o.channel_context->>'channelId'=o.channel_id",
				"SELECT count(*) FROM telegram_callbacks WHERE consumed_at=1 AND channel_context->>'channelId'=channel_id",
				"SELECT count(*) FROM question_messages WHERE question_id='question' AND remote_id='55'",
				"SELECT count(*) FROM channel_webhook_queue WHERE event_id='9' AND payload IS NULL",
			} {
				if n := count(t, conn, query); n != 1 {
					t.Fatalf("%s: %d", query, n)
				}
			}
			for _, source := range []string{"telegram:123:9", "feishu:app:old", "telegram:123:5", "telegram:123:6"} {
				hash := sha256.Sum256([]byte(source))
				if count(t, conn, "SELECT count(*) FROM channel_receipts WHERE source_hash=? AND version=1", hash[:]) != 1 {
					t.Fatal(source)
				}
			}
			postChannelHook(t, d, "/hooks/channels/telegram/default", telegramHookMessage(t, 9, 42, "duplicate"), map[string]string{"X-Telegram-Bot-Api-Secret-Token": "fixture-secret"}, 200)
			postChannelHook(t, d, "/hooks/channels/telegram/default", telegramHookMessage(t, 10, 42, "received"), map[string]string{"X-Telegram-Bot-Api-Secret-Token": "fixture-secret"}, 200)
			waitTaskChannelText(t, tg, "echo: received")
			postChannelHook(t, d, "/hooks/channels/feishu/default", feishuHookText(t, "fresh", "owner", "p2p", "verify-me", "again"), nil, 200)
			fs.waitReply(t, "echo: again")
			wx.batch("next", wxText(43, "owner", "resume"))
			if got := wx.next(t); wxSentText(got) != "echo: resume" || got.Msg.Context != "context43" || got.Msg.To != "owner" {
				t.Fatal(got)
			}
			if count(t, conn, `SELECT count(*) FROM submissions WHERE content IN ('duplicate','already processed')`) != 0 {
				t.Fatal("replayed input")
			}
		})
	}
}

package db_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserKeepsLegacyPairingWhenSelectingProjectAfterUpgrade(t *testing.T) {
	// Given a legacy Bot Main with a paired Telegram user.
	ctx := t.Context()
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "control.sqlite")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 20261230150000); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES('host','Host','','',1),('late','Late','','',1),('coordinator','Coordinator','','',1);
 INSERT INTO feishu_settings(bot_id,app_id,app_secret,brand,owner_id) VALUES('late','app','test','feishu','owner');
 INSERT INTO telegram_settings(bot_id,token,allowed_users) VALUES('host','123:fixture','42');
 BEGIN;
 INSERT INTO sessions(id,bot_id,channel_key,project_id,created_at) VALUES(1,'coordinator','project:a','a',1);
 INSERT INTO projects(id,name,main_session_id,creation_hash,created_at,updated_at) VALUES('a','Atlas',1,x'00',1,1);
 INSERT INTO sessions(id,bot_id,channel_key,created_at) VALUES(2,'host','main',1);
 UPDATE session_id_watermark SET last_id=90;
 COMMIT;`); err != nil {
		t.Fatal(err)
	}
	// When the owner upgrades, the channel still uses Bot Main until explicitly changed.
	if _, err := provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(conn)
	if target, err := db.ChannelTarget(ctx, q, "late", "feishu"); err != nil || target.TargetSessionID != 91 || target.Version != 0 {
		t.Fatal(target, err)
	}
	if target, err := db.ChannelTarget(ctx, q, "host", "telegram"); err != nil || target.TargetSessionID != 2 || target.Version != 0 {
		t.Fatal(target, err)
	}
	channels, err := q.ListChannels(ctx)
	if err != nil || len(channels) != 2 {
		t.Fatal(channels, err)
	}
	channel, err := q.GetSetupChannel(ctx, sqlc.GetSetupChannelParams{MainID: 2, Platform: "telegram"})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := q.SetChannelTarget(ctx, sqlc.SetChannelTargetParams{ID: channel.ID, TargetSessionID: 1}); err != nil || n != 1 {
		t.Fatal(err)
	}
	// Then the same account has access only to the project.
	if target, err := db.ChannelTarget(ctx, q, "host", "telegram"); err != nil || target.TargetSessionID != 1 || target.Version != 1 {
		t.Fatal(target, err)
	}
	for scope, want := range map[int64]int{3: 0, 1: 1, 2: 0} {
		rows, err := q.ScopedChannelAddresses(ctx, sqlc.ScopedChannelAddressesParams{MainID: scope, Destination: "telegram:42"})
		if err != nil || len(rows) != want {
			t.Fatal(scope, rows, err)
		}
	}
	// A referenced session can exist and still fail the Project Main contract.
	if _, err := conn.ExecContext(ctx, `BEGIN;
 INSERT INTO sessions(id,bot_id,channel_key,project_id,created_at) VALUES(92,'coordinator','session:child','b',1);
 INSERT INTO projects(id,name,main_session_id,creation_hash,created_at,updated_at) VALUES('b','Boreal',92,x'01',1,1);
 UPDATE channels SET target_session_id=92 WHERE address='late' AND platform='feishu';
 COMMIT;`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ChannelTarget(ctx, q, "late", "feishu"); !errors.Is(err, db.ErrChannelTarget) {
		t.Fatalf("invalid Main did not block the channel: %v", err)
	}
}

func TestUserCannotReplayLegacyChannelInputsAfterBotDeletion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "control.sqlite")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 20261230150000); err != nil {
		t.Fatal(err)
	}
	// Given messages and commands received before project routing existed.
	if _, err := conn.ExecContext(ctx, `
INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES('old','Old','','',1),('new','New','','',1);
INSERT INTO sessions(id,bot_id,channel_key,created_at) VALUES(1,'old','main',1);
INSERT INTO telegram_album_members(source_key,bot_id,account_id,sender_id,peer,group_key,input_json,received_at)
VALUES ('telegram:123:3','old','123','42','telegram:42','group','{}',1);
INSERT INTO telegram_effects(operation_key,bot_id,account_id,sender_id,peer,source_key,kind,state,created_at)
VALUES ('speech','old','123','42','telegram:42','telegram:123:4','stt','done',1);`); err != nil {
		t.Fatal(err)
	}
	for _, platform := range []string{"telegram", "feishu", "wechat"} {
		if _, err := conn.ExecContext(ctx, `
INSERT INTO submissions(id,session_id,source_key,origin,content,status,created_at)
VALUES(?1,1,?1||':123:1',?1||':42','message','done',1);
INSERT INTO channel_commands(bot_id,source_key,peer,channel_key,command,completed)
VALUES('old',?1||':123:2',?1||':42','main','/help',1);`, platform); err != nil {
			t.Fatal(err)
		}
	}
	// When the upgrade runs and the owner removes the original Bot and its private history.
	if _, err := provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `DELETE FROM channel_commands; DELETE FROM submissions; DELETE FROM channels; DELETE FROM sessions; DELETE FROM bots WHERE id='old';`); err != nil {
		t.Fatal(err)
	}
	// Then re-pairing cannot claim old sources. Fresh IDs and other accounts still work.
	q := sqlc.New(conn)
	for _, platform := range []string{"telegram", "feishu", "wechat"} {
		for _, suffix := range []string{"123:1", "123:2", "123:3", "123:4", "123:5", "456:1"} {
			key := platform + ":" + suffix
			receipt, err := q.PinChannelReceipt(ctx, sqlc.PinChannelReceiptParams{BotID: sql.NullString{String: "new", Valid: true}, Platform: platform, SourceKey: key})
			old := suffix == "123:1" || suffix == "123:2" || (platform == "telegram" && (suffix == "123:3" || suffix == "123:4"))
			if err != nil || receipt.BotID.Valid == old || receipt.Platform != platform {
				t.Errorf("%s: receipt owner %v, error %v", key, receipt.BotID, err)
			}
		}
	}
}

func TestUserCannotDowngradeAwayChannelRevocations(t *testing.T) {
	for name, fixture := range map[string]string{
		"empty": "",
		"returned": `INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES('a','A','','',1),('b','B','','',1);
  INSERT INTO sessions(id,bot_id,channel_key,created_at) VALUES(1,'a','main',1),(2,'b','main',1);
  INSERT INTO channels(id,platform,address,target_session_id) VALUES('1.fixture','telegram','a',1);
  UPDATE channels SET target_session_id=2,version=1;
  UPDATE channels SET target_session_id=1,version=2;`,
		"deleted": `INSERT INTO channel_receipts VALUES(dex_channel_source_hash('telegram:111:1'),NULL,'telegram',0)`,
		"pending": `INSERT INTO channel_receipts VALUES(dex_channel_source_hash('telegram:111:2'),'a','telegram',0)`,
	} {
		t.Run(name, func(t *testing.T) {
			// Given an upgraded database with or without a revocation to preserve.
			ctx := t.Context()
			conn, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "control.sqlite")+"?_pragma=foreign_keys(1)")
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			p, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = p.UpTo(ctx, 20261230162636); err != nil {
				t.Fatal(err)
			}
			if _, err = conn.ExecContext(ctx, fixture); err != nil {
				t.Fatal(err)
			}
			// When a downgrade would lose a version or receipt, it must fail atomically.
			_, err = p.Down(ctx)
			if (err == nil) != (fixture == "") {
				t.Fatalf("downgrade: %v", err)
			}
			if fixture != "" {
				if _, err = conn.ExecContext(ctx, "SELECT * FROM channel_receipts"); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

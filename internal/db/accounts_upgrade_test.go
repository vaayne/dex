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

func TestUserKeepsOriginalWorkspaceAndLastAdmin(t *testing.T) {
	t.Parallel()
	ctx, path := t.Context(), filepath.Join(t.TempDir(), "control.sqlite")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	p, err := goose.NewProvider(goose.DialectSQLite3, old, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.UpTo(ctx, 20261227001328); err != nil {
		t.Fatal(err)
	}
	if _, err = old.ExecContext(ctx, `INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES ('a','A','p','m',1);
 INSERT INTO prompts(id,name,body) VALUES ('saved','saved','private');
 INSERT INTO sessions(id,bot_id,channel_key,execution_id,created_at) VALUES (1,'a','main',1,1)`); err != nil {
		t.Fatal(err)
	}
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var runtime string
	if err = conn.QueryRowContext(ctx, `SELECT runtime_id FROM bot_workspaces w JOIN bots b ON b.id=w.bot_id AND b.owner_id=w.user_id JOIN users u ON u.id=w.user_id JOIN sessions s ON s.bot_id=b.id WHERE s.id=1 AND u.role='admin'`).Scan(&runtime); err != nil || runtime != "a" {
		t.Fatalf("workspace %q: %v", runtime, err)
	}
	for _, stmt := range []string{"DELETE FROM users", "UPDATE users SET role='user'", "UPDATE users SET disabled_at=1"} {
		if _, err = conn.ExecContext(ctx, stmt); err == nil {
			t.Fatalf("lost last admin via %s", stmt)
		}
	}
	q := sqlc.New(conn)
	if saved, err := q.GetPrompt(ctx, sqlc.GetPromptParams{ID: "saved", UserID: "owner"}); err != nil || saved.Body != "private" {
		t.Fatalf("original prompt: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO prompts(id,name,body) VALUES ('missing-owner','missing-owner','private')`); err == nil {
		t.Fatal("Prompt without an owner was accepted")
	}
	if allowed, err := q.LegacyAccessAllowed(ctx); err != nil || !allowed.Bool {
		t.Fatalf("owner access: %v %v", allowed, err)
	}
	if _, err = conn.ExecContext(ctx, `INSERT INTO user_tokens(digest,user_id,created_at) VALUES(randomblob(32),'owner',1)`); err != nil {
		t.Fatal(err)
	}
	if allowed, err := q.LegacyAccessAllowed(ctx); err != nil || allowed.Bool {
		t.Fatalf("legacy access after first account token: %v %v", allowed, err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO users(id,name,role,default_bot_id,created_at) VALUES('b','B','user','b',2)`); err != nil {
		t.Fatal(err)
	}
	if allowed, err := q.LegacyAccessAllowed(ctx); err != nil || allowed.Bool {
		t.Fatalf("legacy access after upgrade: %v %v", allowed, err)
	}
	upgraded, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = upgraded.Down(ctx); err == nil {
		t.Fatal("downgraded a multi-user database")
	}
	if allowed, err := q.LegacyAccessAllowed(ctx); err != nil || allowed.Bool {
		t.Fatalf("legacy access after rejected downgrade: %v %v", allowed, err)
	}
}

func TestUserUpgradeRetiresTokensSeenByAdministrators(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	p, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.UpTo(ctx, 20261228160004); err != nil {
		t.Fatal(err)
	}
	if _, err = conn.ExecContext(ctx, `INSERT INTO users(id,name,role,default_bot_id,created_at) VALUES('m','Member','user','private',1);
		INSERT INTO user_tokens(digest,user_id,created_at) VALUES(zeroblob(32),'owner',1),(randomblob(32),'m',2)`); err != nil {
		t.Fatal(err)
	}
	var member []byte
	if err = conn.QueryRowContext(ctx, "SELECT digest FROM user_tokens WHERE user_id='m'").Scan(&member); err != nil {
		t.Fatal(err)
	}
	if _, err = p.UpTo(ctx, 20261228160006); err != nil {
		t.Fatal(err)
	}
	if _, err = conn.ExecContext(ctx, `
		INSERT INTO users(id,name,role,default_bot_id,created_at) VALUES('claimed','Claimed','user','claimed-bot',3);
		INSERT INTO bots(id,name,model_provider,model_id,owner_id,created_at)
		VALUES('claimed-bot','Claimed Bot','','','claimed',3);
		INSERT INTO sessions(id,bot_id,user_id,channel_key,created_at)
		VALUES(50,'claimed-bot','claimed','main',4);
		INSERT INTO user_tokens(digest,user_id,created_at) VALUES(randomblob(32),'claimed',3);
		INSERT INTO prompts(id,name,body,user_id) VALUES('member-prompt','same','member-only','claimed');
		INSERT INTO prompts(id,name,body,user_id) VALUES('owner-prompt','same','owner-only','owner');
	`); err != nil {
		t.Fatal(err)
	}
	var claimed []byte
	if err = conn.QueryRowContext(ctx, "SELECT digest FROM user_tokens WHERE user_id='claimed'").Scan(&claimed); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(conn)
	if _, err = q.AuthenticateUser(ctx, member); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("exposed token accepted: %v", err)
	}
	if owner, err := q.AuthenticateUser(ctx, make([]byte, 32)); err != nil || owner.ID != "owner" {
		t.Fatalf("offline owner lost access: %v", err)
	}
	holder, err := q.AuthenticateUser(ctx, claimed)
	if err != nil || holder.ID != "claimed" || holder.DefaultBotID != "claimed-bot" {
		t.Fatalf("claim holder lost access or default Bot: %v", err)
	}
	params := sqlc.GetSessionByKeyParams{UserID: holder.ID, BotID: holder.DefaultBotID, ChannelKey: "main"}
	if session, err := q.GetSessionByKey(ctx, params); err != nil || session.ID != 50 {
		t.Fatalf("claim holder lost original Session: %v", err)
	}
	params.UserID = "owner"
	if _, err = q.GetSessionByKey(ctx, params); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("member Session moved to owner: %v", err)
	}
	for user, want := range map[string]string{"owner": "owner-only", "claimed": "member-only"} {
		var got string
		if err := conn.QueryRowContext(ctx, `SELECT body FROM prompts WHERE user_id=? AND name='same'`, user).Scan(&got); err != nil || got != want {
			t.Fatalf("Prompt ownership after upgrade for %s: %q, %v", user, got, err)
		}
	}
}

func TestUserRetiresUnverifiedPreviewRunnerAssignment(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	p, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.UpTo(ctx, 20261228160007); err != nil {
		t.Fatal(err)
	}
	if _, err = conn.ExecContext(ctx, `
		INSERT INTO users(id,name,role,default_bot_id,created_at) VALUES('member','Member','user','member',1);
		INSERT INTO runners(id,name,kind,shareable,created_at,updated_at)
		VALUES('shared','Shared','runner',1,1,1),('personal','Personal','runner',1,1,1);
		INSERT INTO runner_pairing(runner_id,credential_digest)
		VALUES('shared','shared-fixture'),('personal','personal-fixture');
		INSERT INTO resource_grants(kind,resource_id,user_id,granted_by,created_at)
		VALUES('runner','shared','member','owner',1);
	`); err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(conn)
	if _, err = q.ExecutionRunner(ctx, sqlc.ExecutionRunnerParams{UserID: "member", RunnerID: "shared"}); err != nil {
		t.Fatalf("preview assignment: %v", err)
	}

	if _, err = p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"owner", "member"} {
		if _, err = q.ExecutionRunner(ctx, sqlc.ExecutionRunnerParams{UserID: user, RunnerID: "shared"}); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("unverified Runner still available to %s: %v", user, err)
		}
	}
	if _, err = q.GetRunnerCredential(ctx, "shared"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unverified Runner enrollment still active: %v", err)
	}
	if _, err = q.ExecutionRunner(ctx, sqlc.ExecutionRunnerParams{UserID: "owner", RunnerID: "personal"}); err != nil {
		t.Fatalf("personal Runner unavailable: %v", err)
	}
	if _, err = q.GetRunnerCredential(ctx, "personal"); err != nil {
		t.Fatalf("personal Runner enrollment lost: %v", err)
	}
}
